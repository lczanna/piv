package execute

import (
	"encoding/xml"
	"fmt"
	"io"
	"log"
	"strings"
	"time"

	"piv/internal/model"
	"piv/internal/sql"
	"piv/internal/xmla/soap"
)

// NativeExecuteStream is a prepared Native Execute response that can render
// directly to a transport writer without materializing XML, BINXML, or XPRESS.
type NativeExecuteStream struct {
	req       Request
	statement string
	sessionID string
	started   time.Time
	timings   executePlanTimings
	profile   sql.QueryProfile

	empty bool

	cube              *model.CubeConfig
	cellProps         map[string]struct{}
	dimensionProps    []string
	dimensionPropAxes map[string]struct{}
	layout            axisRenderLayout
	suppressCells     bool
	renderOptions     renderOptions
	renderTiming      *renderStageTimings
	directBinary      *directOneAxisMDDataSet
}

var errDirectAxisBatchFallback = fmt.Errorf("direct one-axis Arrow batch fallback")

func (h *Handler) PrepareNativeExecuteStream(req Request, sessionID string, preferBinary bool) (*NativeExecuteStream, error) {
	started := time.Now()
	ctx := requestContext(req)
	statement := strings.TrimSpace(req.Statement)
	statement = rewriteCompactMemberUniqueNames(sessionID, statement)
	if statement == "" {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return &NativeExecuteStream{
			req:       req,
			statement: statement,
			sessionID: sessionID,
			started:   started,
			empty:     true,
		}, nil
	}
	if envBool("PIV_XMLA_BINXML_DEBUG_EMPTY_EXECUTE", false) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		log.Printf(
			"XMLA BINXML debug-empty execute enabled session=%t statement_len=%d include_schema=%t",
			sessionID != "",
			len(statement),
			includeMDDataSetSchema(),
		)
		return &NativeExecuteStream{
			req:       req,
			statement: statement,
			sessionID: sessionID,
			started:   started,
			empty:     true,
		}, nil
	}

	prepared, timings, err := h.prepareExecutePlan(statement)
	if err != nil {
		logExecuteStages(req, statement, timings.Parse, timings.Prepare, timings.Translate, 0, 0, 0, time.Since(started), err)
		return nil, err
	}
	if h.Backend == nil {
		err := fmt.Errorf("execute backend is nil")
		logExecuteStages(req, statement, timings.Parse, timings.Prepare, timings.Translate, 0, 0, 0, time.Since(started), err)
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		logExecuteStages(req, statement, timings.Parse, timings.Prepare, timings.Translate, 0, 0, 0, time.Since(started), err)
		return nil, err
	}

	renderOpts := h.renderOptions
	renderOpts.normalizeAxis = preferBinary && NormalizeAxisRequested(req.Properties)
	if h.workbook != nil {
		var finish func()
		prepared, finish = h.workbook.begin(h.Backend, prepared)
		defer finish()
	}
	renderOpts.Context = ctx
	h.rememberDrillBase(prepared)
	// The streaming path should not build one large cached Axis1 XML fragment.
	renderOpts.RawAxisXML = false
	renderTiming := &renderStageTimings{}
	renderOpts.Timing = renderTiming

	var syntheticResult executeSQLResult
	synthetic := false
	if syntheticPrepared, result, ok := tryPrepareDataLimitMembersExecute(prepared); ok {
		prepared = syntheticPrepared
		syntheticResult = result
		synthetic = true
	}

	rowAxis := analyzeAxisExpression(axisExpression(prepared.Query, true))
	suppressCells := shouldSuppressCellData(prepared.Layout, prepared.Translated, rowAxis)
	cellProps := requestedCellProps(prepared.Query)
	dimProps, dimPropAxes := requestedDimensionProps(prepared.Query)
	if !synthetic && preferBinary {
		if batchBackend, ok := h.Backend.(sql.ArrowBatchBackend); ok {
			if build, ok := prepareDirectOneAxisBuildPlan(prepared, suppressCells, renderOpts); ok {
				if builder, ok := newDirectAxisEntryBuilder(prepared.Translated, build.targetPlan, build.targetAxis, build.measureAlias, build.axis == visibleAxisLimitAxis0); ok {
					executeStarted := time.Now()
					batchErr := batchBackend.ExecuteArrowColumnsBatches(prepared.Translated.SQL, projectedExecuteColumns(prepared.Translated), func(batch *sql.ColumnarResult) error {
						if err := renderOpts.checkCancelled(); err != nil {
							return err
						}
						if !builder.AppendPayload(batch) {
							return errDirectAxisBatchFallback
						}
						return nil
					})
					profile := queryProfileFromBackend(h.Backend, time.Since(executeStarted))
					if batchErr == nil {
						if entries, ok := builder.Finish(); ok {
							return &NativeExecuteStream{
								req:               req,
								statement:         statement,
								sessionID:         sessionID,
								started:           started,
								timings:           timings,
								profile:           profile,
								empty:             false,
								cube:              prepared.Cube,
								cellProps:         cellProps,
								dimensionProps:    dimProps,
								dimensionPropAxes: dimPropAxes,
								suppressCells:     suppressCells,
								renderOptions:     renderOpts,
								renderTiming:      renderTiming,
								directBinary:      build.newDataSet(prepared, sessionID, entries, cellProps, dimProps, dimPropAxes, renderOpts, time.Now()),
							}, nil
						}
					} else if batchErr != errDirectAxisBatchFallback {
						logExecuteStages(req, statement, timings.Parse, timings.Prepare, timings.Translate, profile.SQLElapsed, profile.FetchElapsed, 0, time.Since(started), batchErr)
						return nil, batchErr
					}
				}
			}
		}
	}

	var sqlResult executeSQLResult
	var profile sql.QueryProfile
	if synthetic {
		sqlResult = syntheticResult
		profile = syntheticResult.QueryProfile
	} else {
		executeStarted := time.Now()
		sqlResult, err = h.executePreparedSQLForNative(prepared, renderOpts)
		profile = sqlResult.QueryProfile
		if profile.SQLElapsed == 0 && profile.FetchElapsed == 0 {
			profile = queryProfileFromBackend(h.Backend, time.Since(executeStarted))
		}
	}
	if err != nil {
		logExecuteStages(req, statement, timings.Parse, timings.Prepare, timings.Translate, profile.SQLElapsed, profile.FetchElapsed, 0, time.Since(started), err)
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		logExecuteStages(req, statement, timings.Parse, timings.Prepare, timings.Translate, profile.SQLElapsed, profile.FetchElapsed, 0, time.Since(started), err)
		return nil, err
	}

	source := sqlResult.source()

	if preferBinary {
		if directBinary, ok := tryBuildDirectOneAxisMDDataSet(
			prepared,
			sqlResult,
			sessionID,
			cellProps,
			dimProps,
			dimPropAxes,
			suppressCells,
			renderOpts,
		); ok {
			return &NativeExecuteStream{
				req:               req,
				statement:         statement,
				sessionID:         sessionID,
				started:           started,
				timings:           timings,
				profile:           profile,
				empty:             false,
				cube:              prepared.Cube,
				cellProps:         cellProps,
				dimensionProps:    dimProps,
				dimensionPropAxes: dimPropAxes,
				suppressCells:     suppressCells,
				renderOptions:     renderOpts,
				renderTiming:      renderTiming,
				directBinary:      directBinary,
			}, nil
		}
	}
	layout := buildAxisRenderLayoutWithSource(prepared.Layout, prepared.Translated, prepared.Cube, prepared.Query, source, h.Backend, renderOpts)
	if err := renderOpts.checkCancelled(); err != nil {
		logExecuteStages(req, statement, timings.Parse, timings.Prepare, timings.Translate, profile.SQLElapsed, profile.FetchElapsed, 0, time.Since(started), err)
		return nil, err
	}

	return &NativeExecuteStream{
		req:               req,
		statement:         statement,
		sessionID:         sessionID,
		started:           started,
		timings:           timings,
		profile:           profile,
		empty:             len(prepared.Layout.MeasureAliases) == 0,
		cube:              prepared.Cube,
		cellProps:         cellProps,
		dimensionProps:    dimProps,
		dimensionPropAxes: dimPropAxes,
		layout:            layout,
		suppressCells:     suppressCells,
		renderOptions:     renderOpts,
		renderTiming:      renderTiming,
	}, nil
}

func (s *NativeExecuteStream) WriteTextEnvelopeTo(w io.Writer) error {
	return soap.WriteEnvelope(w, s.sessionID, s.WriteTextBodyTo)
}

func (s *NativeExecuteStream) WriteTextBodyTo(w io.Writer) error {
	renderStarted := time.Now()
	var err error
	if s.directBinary != nil {
		err = fmt.Errorf("direct binary Native Execute stream cannot render text")
		s.logRender(time.Since(renderStarted), err)
		return err
	}
	if s.empty {
		_, err = w.Write(BuildEmptyMDDataSetBody())
	} else {
		err = writeMDDataSetBodyFromLayout(
			w,
			s.cube,
			s.dimensionProps,
			s.dimensionPropAxes,
			s.cellProps,
			s.layout,
			s.suppressCells,
			s.renderOptions,
		)
	}
	s.logRender(time.Since(renderStarted), err)
	return err
}

func (s *NativeExecuteStream) WriteBinaryEnvelopeTo(w io.Writer) error {
	renderStarted := time.Now()
	var err error
	if s.empty {
		err = soap.EncodeXMLTokenStreamResponseToWriter(w, func(emit func(xml.Token) error) error {
			return emitEmptyMDDataSetEnvelopeTokens(emit, s.sessionID)
		})
	} else if s.directBinary != nil {
		err = s.directBinary.WriteBinaryEnvelopeTo(w)
	} else {
		layout := compactLayoutMemberUniqueNames(s.layout, s.sessionID)
		if !includeMDDataSetSchema() {
			err = writeCompiledMDDataSetEnvelopeTo(
				w,
				s.sessionID,
				s.cube,
				filteredBinaryDimensionProps(s.dimensionProps),
				s.dimensionPropAxes,
				s.cellProps,
				layout,
				s.suppressCells,
				s.renderOptions,
				nil,
			)
		} else {
			err = soap.EncodeXMLTokenStreamResponseToWriter(w, func(emit func(xml.Token) error) error {
				return emitMDDataSetEnvelopeTokens(
					emit,
					s.sessionID,
					s.cube,
					s.dimensionProps,
					s.dimensionPropAxes,
					s.cellProps,
					layout,
					s.suppressCells,
					s.renderOptions,
				)
			})
		}
	}
	s.logRender(time.Since(renderStarted), err)
	return err
}

func (s *NativeExecuteStream) logRender(renderElapsed time.Duration, err error) {
	logExecuteStages(
		s.req,
		s.statement,
		s.timings.Parse,
		s.timings.Prepare,
		s.timings.Translate,
		s.profile.SQLElapsed,
		s.profile.FetchElapsed,
		renderElapsed,
		time.Since(s.started),
		err,
	)
	logExecuteRenderDetail(s.req, s.statement, s.renderTiming, renderElapsed)
}
