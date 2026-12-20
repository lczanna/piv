package execute

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"log"
	"os"
	"regexp"
	"strings"
	"time"

	"piv/internal/mdx"
	"piv/internal/model"
	"piv/internal/sql"
	"piv/internal/xmla/soap"
)

var withMemberChildrenCountRE = regexp.MustCompile(`(?is)WITH\s+MEMBER\s+\[Measures\]\.([A-Za-z0-9_ ]+)\s+As\s+'AddCalculatedMembers\(\[([^\]]+)\]\.\[([^\]]+)\]\.currentmember\.children\)\.count'`)
var allMembersSelectRE = regexp.MustCompile(`(?is)SELECT\s+\{ADDCALCULATEDMEMBERS\(\{\[([^\]]+)\]\.\[([^\]]+)\]\.\[(?:\(ALL\)|ALL)\]\.MEMBERS\}\)\}`)
var fromCubeRE = regexp.MustCompile(`(?is)\bFROM\s+\[([^\]]+)\]`)

// Request is a normalized Execute request.
type Request struct {
	Context    context.Context
	SessionID  string
	Statement  string
	Format     string
	Properties map[string]string
}

// Handler serves XMLA Execute requests.
type Handler struct {
	Config        *model.CatalogConfig
	Backend       sql.Backend
	Parser        *mdx.Parser
	renderOptions renderOptions
	planCache     *executePlanCache
	workbook      *workbookLearner
}

// NewHandler creates an Execute handler.
func NewHandler(config *model.CatalogConfig, backend sql.Backend) *Handler {
	opts := loadRenderOptionsFromEnv(true)
	opts.drill = newDrillOptimizer(backend)
	return &Handler{
		Config:        config,
		Backend:       backend,
		Parser:        &mdx.Parser{},
		renderOptions: opts,
		planCache:     newExecutePlanCache(128),
		workbook:      newWorkbookLearner(backend),
	}
}

// Handle executes an MDX request and returns XML response bytes.
func (h *Handler) Handle(req Request) ([]byte, error) {
	body, err := h.HandleBody(req)
	if err != nil {
		return nil, err
	}
	return soap.BuildEnvelope(body, ""), nil
}

// HandleBody executes an MDX request and returns the XMLA response body fragment.
func (h *Handler) HandleBody(req Request) ([]byte, error) {
	body, _, err := h.handle(req, "", false)
	return body, err
}

// HandleBinaryEnvelope executes a Native MDDataSet request and returns a binary XML SOAP envelope.
func (h *Handler) HandleBinaryEnvelope(req Request, sessionID string) ([]byte, error) {
	_, binary, err := h.handle(req, sessionID, true)
	if err != nil {
		return nil, err
	}
	if len(binary) == 0 {
		return nil, fmt.Errorf("binary envelope not available")
	}
	return binary, nil
}

func (h *Handler) handle(req Request, sessionID string, wantBinary bool) ([]byte, []byte, error) {
	started := time.Now()
	ctx := requestContext(req)
	if strings.TrimSpace(sessionID) == "" {
		sessionID = strings.TrimSpace(req.SessionID)
	}
	statement := strings.TrimSpace(req.Statement)
	statement = rewriteCompactMemberUniqueNames(sessionID, statement)
	if statement == "" {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if wantBinary {
			binary, err := buildEmptyMDDataSetBinaryEnvelope(sessionID)
			return nil, binary, err
		}
		return BuildEmptyMDDataSetBody(), nil, nil
	}
	if wantBinary && envBool("PIV_XMLA_BINXML_DEBUG_EMPTY_EXECUTE", false) {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		log.Printf(
			"XMLA BINXML debug-empty execute enabled session=%t statement_len=%d include_schema=%t",
			sessionID != "",
			len(statement),
			includeMDDataSetSchema(),
		)
		binary, err := buildEmptyMDDataSetBinaryEnvelope(sessionID)
		return nil, binary, err
	}

	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if mdx.IsDrillthrough(statement) {
		body, err := h.drillthrough(req, statement)
		if err != nil || !wantBinary {
			return body, nil, err
		}
		binary, err := soap.EncodeTextXMLResponseToBinary(soap.BuildEnvelope(body, sessionID))
		return nil, binary, err
	}
	prepared, timings, err := h.prepareExecutePlan(statement)
	parseElapsed := timings.Parse
	prepElapsed := timings.Prepare
	translateElapsed := timings.Translate
	if err != nil {
		logExecuteStages(req, statement, parseElapsed, prepElapsed, translateElapsed, 0, 0, 0, time.Since(started), err)
		return nil, nil, err
	}
	if h.workbook != nil {
		var finish func()
		prepared, finish = h.workbook.begin(h.Backend, prepared)
		defer finish()
	}
	mdxQuery := prepared.Query
	cube := prepared.Cube
	translated := prepared.Translated
	plan := prepared.Layout

	if h.Backend == nil {
		err := fmt.Errorf("execute backend is nil")
		logExecuteStages(req, statement, parseElapsed, prepElapsed, translateElapsed, 0, 0, 0, time.Since(started), err)
		return nil, nil, err
	}

	if err := ctx.Err(); err != nil {
		logExecuteStages(req, statement, parseElapsed, prepElapsed, translateElapsed, 0, 0, 0, time.Since(started), err)
		return nil, nil, err
	}
	format := strings.ToLower(strings.TrimSpace(req.Format))
	renderOptions := h.renderOptions
	renderOptions.Context = ctx
	if format == "native" {
		h.rememberDrillBase(prepared)
	}

	executeStarted := time.Now()
	var sqlResult executeSQLResult
	synthetic := false
	if syntheticPrepared, syntheticResult, ok := tryPrepareDataLimitMembersExecute(prepared); ok && format != "tabular" {
		prepared = syntheticPrepared
		mdxQuery = prepared.Query
		cube = prepared.Cube
		translated = prepared.Translated
		plan = prepared.Layout
		sqlResult = syntheticResult
		synthetic = true
	} else if format == "tabular" {
		sqlResult, err = h.executePreparedSQL(translated)
	} else {
		sqlResult, err = h.executePreparedSQLForNative(prepared, renderOptions)
	}
	queryProfile := sqlResult.QueryProfile
	if !synthetic && queryProfile.SQLElapsed == 0 && queryProfile.FetchElapsed == 0 {
		queryProfile = queryProfileFromBackend(h.Backend, time.Since(executeStarted))
	}
	if err != nil {
		logExecuteStages(req, statement, parseElapsed, prepElapsed, translateElapsed, queryProfile.SQLElapsed, queryProfile.FetchElapsed, 0, time.Since(started), err)
		return nil, nil, err
	}

	if err := ctx.Err(); err != nil {
		logExecuteStages(req, statement, parseElapsed, prepElapsed, translateElapsed, queryProfile.SQLElapsed, queryProfile.FetchElapsed, 0, time.Since(started), err)
		return nil, nil, err
	}
	renderStarted := time.Now()
	if format == "tabular" {
		if sqlResult.ArrowPayload != nil {
			if resp, handled, err := BuildTabularRowsetForExecuteBodyWithPayload(translated, cube, mdxQuery, sqlResult.ArrowPayload, &renderOptions); handled {
				renderElapsed := time.Since(renderStarted)
				logExecuteStages(req, statement, parseElapsed, prepElapsed, translateElapsed, queryProfile.SQLElapsed, queryProfile.FetchElapsed, renderElapsed, time.Since(started), err)
				return resp, nil, err
			}
		}
		resp, err := buildTabularRowsetForExecuteWithSourceBody(translated, cube, mdxQuery, newRowRenderResultSource(sqlResult.QueryRows), &renderOptions)
		renderElapsed := time.Since(renderStarted)
		logExecuteStages(req, statement, parseElapsed, prepElapsed, translateElapsed, queryProfile.SQLElapsed, queryProfile.FetchElapsed, renderElapsed, time.Since(started), err)
		return resp, nil, err
	}
	if wantBinary {
		if sqlResult.RenderSource != nil {
			resp, err := buildMDDataSetBinaryEnvelopeWithSource(plan, translated, cube, mdxQuery, sqlResult.RenderSource, h.Backend, sessionID, &renderOptions)
			renderElapsed := time.Since(renderStarted)
			logExecuteStages(req, statement, parseElapsed, prepElapsed, translateElapsed, queryProfile.SQLElapsed, queryProfile.FetchElapsed, renderElapsed, time.Since(started), err)
			return nil, resp, err
		}
		if sqlResult.ArrowPayload != nil {
			if resp, handled, err := buildMDDataSetBinaryEnvelopeWithPayload(plan, translated, cube, mdxQuery, sqlResult.ArrowPayload, h.Backend, sessionID, &renderOptions); handled {
				renderElapsed := time.Since(renderStarted)
				logExecuteStages(req, statement, parseElapsed, prepElapsed, translateElapsed, queryProfile.SQLElapsed, queryProfile.FetchElapsed, renderElapsed, time.Since(started), err)
				return nil, resp, err
			}
		}
		resp, err := buildMDDataSetBinaryEnvelopeWithSource(plan, translated, cube, mdxQuery, newRowRenderResultSource(sqlResult.QueryRows), h.Backend, sessionID, &renderOptions)
		renderElapsed := time.Since(renderStarted)
		logExecuteStages(req, statement, parseElapsed, prepElapsed, translateElapsed, queryProfile.SQLElapsed, queryProfile.FetchElapsed, renderElapsed, time.Since(started), err)
		return nil, resp, err
	}
	if sqlResult.ArrowPayload != nil {
		resp, handled, err := buildMDDataSetBodyWithPayload(plan, translated, cube, mdxQuery, sqlResult.ArrowPayload, h.Backend, &renderOptions)
		if handled {
			renderElapsed := time.Since(renderStarted)
			logExecuteStages(req, statement, parseElapsed, prepElapsed, translateElapsed, queryProfile.SQLElapsed, queryProfile.FetchElapsed, renderElapsed, time.Since(started), err)
			return resp, nil, err
		}
	}
	resp, err := buildMDDataSetBodyWithSource(plan, translated, cube, mdxQuery, sqlResult.source(), h.Backend, &renderOptions)
	renderElapsed := time.Since(renderStarted)
	logExecuteStages(req, statement, parseElapsed, prepElapsed, translateElapsed, queryProfile.SQLElapsed, queryProfile.FetchElapsed, renderElapsed, time.Since(started), err)
	return resp, nil, err
}

func requestContext(req Request) context.Context {
	if req.Context != nil {
		return req.Context
	}
	return context.Background()
}

type executeSQLResult struct {
	QueryRows    []sql.Row
	ArrowPayload *sql.ColumnarResult
	RenderSource renderResultSource
	QueryProfile sql.QueryProfile
}

func (r executeSQLResult) source() renderResultSource {
	if r.RenderSource != nil {
		return r.RenderSource
	}
	if r.ArrowPayload != nil {
		return newColumnRenderResultSource(r.ArrowPayload)
	}
	return newRowRenderResultSource(r.QueryRows)
}

func (h *Handler) executePreparedSQL(translated *sql.TranslatedQuery) (executeSQLResult, error) {
	if columns := projectedExecuteColumns(translated); len(columns) > 0 {
		arrowPayload, err := h.Backend.ExecuteArrowColumns(translated.SQL, columns)
		if err == nil {
			return executeSQLResult{ArrowPayload: arrowPayload}, nil
		}
		if !shouldFallbackFromExecuteArrow(err) {
			return executeSQLResult{}, fmt.Errorf("sql execution failed: %w", err)
		}
	}
	arrowPayload, err := h.Backend.ExecuteArrow(translated.SQL)
	if err == nil {
		return executeSQLResult{ArrowPayload: arrowPayload}, nil
	}
	if !shouldFallbackFromExecuteArrow(err) {
		return executeSQLResult{}, fmt.Errorf("sql execution failed: %w", err)
	}
	queryRows, err := h.Backend.Execute(translated.SQL)
	if err != nil {
		return executeSQLResult{}, fmt.Errorf("sql execution failed: %w", err)
	}
	return executeSQLResult{QueryRows: queryRows}, nil
}

func (h *Handler) executePreparedSQLForNative(prepared *preparedExecutePlan, renderOptions renderOptions) (executeSQLResult, error) {
	if prepared == nil {
		return executeSQLResult{}, fmt.Errorf("execute plan is nil")
	}
	if source, handled, profile, err := tryExecutePrelimitedVisibleAxisSQL(h.Backend, prepared.Cube, prepared.Translated, prepared.Layout, prepared.Query, renderOptions); handled {
		if err != nil {
			return executeSQLResult{}, fmt.Errorf("sql execution failed: %w", err)
		}
		return executeSQLResult{RenderSource: source, QueryProfile: profile}, nil
	}
	sqlResult, err := h.executePreparedSQL(prepared.Translated)
	if err != nil {
		return executeSQLResult{}, err
	}
	if source, handled := tryBuildPrelimitedVisibleAxisSourceFromPayload(sqlResult.ArrowPayload, prepared.Translated, prepared.Layout, prepared.Query, renderOptions); handled {
		return executeSQLResult{RenderSource: source}, nil
	}
	return sqlResult, nil
}

func projectedExecuteColumns(translated *sql.TranslatedQuery) []string {
	if translated == nil || len(translated.Columns) == 0 {
		return nil
	}
	out := make([]string, 0, len(translated.Columns))
	seen := map[string]struct{}{}
	for _, column := range translated.Columns {
		column = strings.TrimSpace(column)
		if column == "" {
			continue
		}
		if _, ok := seen[column]; ok {
			continue
		}
		seen[column] = struct{}{}
		out = append(out, column)
	}
	return out
}

func buildEmptyMDDataSetBinaryEnvelope(sessionID string) ([]byte, error) {
	return soap.EncodeXMLTokenStreamToBinary(func(emit func(xml.Token) error) error {
		return emitEmptyMDDataSetEnvelopeTokens(emit, sessionID)
	})
}

func queryProfileFromBackend(backend sql.Backend, fallback time.Duration) sql.QueryProfile {
	profiler, ok := backend.(sql.ProfilingBackend)
	if !ok {
		return sql.QueryProfile{SQLElapsed: fallback}
	}
	profile := profiler.LastQueryProfile()
	if profile.SQLElapsed == 0 && profile.FetchElapsed == 0 {
		profile.SQLElapsed = fallback
	}
	return profile
}

func shouldFallbackFromExecuteArrow(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, sql.ErrNotImplemented) {
		return true
	}
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	if msg == "no arrow payload configured" || msg == "no projected arrow payload configured" {
		return true
	}
	return strings.Contains(msg, "arrow") && strings.Contains(msg, "not implemented")
}

func injectWithMemberChildrenCount(query *mdx.MdxQuery, statement string, cube *model.CubeConfig) {
	if query == nil || cube == nil {
		return
	}
	if query.WithMeasures == nil {
		query.WithMeasures = map[string]mdx.CalcMeasure{}
	}
	matches := withMemberChildrenCountRE.FindAllStringSubmatch(statement, -1)
	for _, match := range matches {
		if len(match) < 4 {
			continue
		}
		name := strings.TrimSpace(match[1])
		dimName := strings.TrimSpace(match[2])
		levelName := strings.TrimSpace(match[3])
		if name == "" || dimName == "" || levelName == "" {
			continue
		}
		dim, level := cube.FindLevel(dimName, levelName)
		if dim == nil || level == nil || strings.TrimSpace(level.Column) == "" {
			continue
		}
		query.WithMeasures[name] = mdx.CalcMeasure{
			Agg:    "cchildren",
			Column: level.Column,
		}
	}
}

// PredictivePrewarmStatements returns speculative follow-up statements for cache prewarm.
func (h *Handler) PredictivePrewarmStatements(statement string, maxMembers int) []string {
	_ = maxMembers
	statement = strings.TrimSpace(statement)
	if statement == "" {
		return nil
	}
	upper := strings.ToUpper(statement)
	if strings.Contains(upper, "DRILLDOWNLEVEL(") || strings.Contains(upper, "DRILLDOWNMEMBER(") {
		return nil
	}

	candidates := []string{}
	if strings.Contains(statement, ".Members") {
		candidates = append(candidates, strings.Replace(statement, ".Members", ".Children", 1))
	}
	if strings.Contains(upper, ".MEMBERS") {
		candidates = append(candidates, strings.Replace(upper, ".MEMBERS", ".CHILDREN", 1))
	}
	if memberChildrenProbe := deriveAllMembersCChildrenProbe(statement); memberChildrenProbe != "" {
		candidates = append(candidates, memberChildrenProbe)
	}

	out := make([]string, 0, len(candidates))
	seen := map[string]struct{}{}
	for _, candidate := range candidates {
		candidate = normalizeAllMemberChildren(candidate)
		candidate = strings.TrimSpace(candidate)
		if candidate == "" || candidate == statement {
			continue
		}
		if _, ok := seen[candidate]; ok {
			continue
		}
		seen[candidate] = struct{}{}
		out = append(out, candidate)
	}
	return out
}

func normalizeAllMemberChildren(statement string) string {
	statement = strings.Replace(statement, "[(All)].Children", "[All].Children", 1)
	statement = strings.Replace(statement, "[(ALL)].CHILDREN", "[ALL].CHILDREN", 1)
	return statement
}

func deriveAllMembersCChildrenProbe(statement string) string {
	match := allMembersSelectRE.FindStringSubmatch(statement)
	if len(match) < 3 {
		return ""
	}
	dimension := strings.TrimSpace(match[1])
	hierarchy := strings.TrimSpace(match[2])
	if dimension == "" || hierarchy == "" {
		return ""
	}
	cubeMatch := fromCubeRE.FindStringSubmatch(statement)
	if len(cubeMatch) < 2 {
		return ""
	}
	cube := strings.TrimSpace(cubeMatch[1])
	if cube == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(statement) + 196)
	b.WriteString("WITH MEMBER [Measures].cChildren As 'AddCalculatedMembers(")
	b.WriteString("[")
	b.WriteString(dimension)
	b.WriteString("].[")
	b.WriteString(hierarchy)
	b.WriteString("].currentmember.children).count' ")
	b.WriteString("Set FilteredMembers As '{")
	b.WriteString("[")
	b.WriteString(dimension)
	b.WriteString("].[")
	b.WriteString(hierarchy)
	b.WriteString("].[All]")
	b.WriteString("}' ")
	b.WriteString("Select {[Measures].cChildren} on ROWS, ")
	b.WriteString("Hierarchize(Generate(FilteredMembers, Ascendants(")
	b.WriteString("[")
	b.WriteString(dimension)
	b.WriteString("].[")
	b.WriteString(hierarchy)
	b.WriteString("].currentmember))) ")
	b.WriteString("DIMENSION PROPERTIES PARENT_UNIQUE_NAME, MEMBER_TYPE ON COLUMNS ")
	b.WriteString("FROM [")
	b.WriteString(cube)
	b.WriteString("]")
	return b.String()
}

func logExecuteStages(req Request, statement string, parseElapsed time.Duration, prepElapsed time.Duration, translateElapsed time.Duration, sqlElapsed time.Duration, fetchElapsed time.Duration, renderElapsed time.Duration, totalElapsed time.Duration, err error) {
	if !envExecuteFlag("PIV_XMLA_LOG_EXECUTE_STAGES", false) {
		return
	}
	compact := strings.Join(strings.Fields(statement), " ")
	if len(compact) > 1000 {
		compact = compact[:1000] + "...<truncated>"
	}
	format := strings.ToLower(strings.TrimSpace(req.Format))
	if format == "" {
		format = "native"
	}
	if err != nil {
		log.Printf("XMLA execute format=%s total=%s parse=%s prep=%s translate=%s sql=%s fetch=%s render=%s err=%v mdx=%s", format, roundStage(totalElapsed), roundStage(parseElapsed), roundStage(prepElapsed), roundStage(translateElapsed), roundStage(sqlElapsed), roundStage(fetchElapsed), roundStage(renderElapsed), err, compact)
		return
	}
	log.Printf("XMLA execute format=%s total=%s parse=%s prep=%s translate=%s sql=%s fetch=%s render=%s mdx=%s", format, roundStage(totalElapsed), roundStage(parseElapsed), roundStage(prepElapsed), roundStage(translateElapsed), roundStage(sqlElapsed), roundStage(fetchElapsed), roundStage(renderElapsed), compact)
}

func logExecuteRenderDetail(req Request, statement string, timings *renderStageTimings, renderWriteElapsed time.Duration) {
	if !envExecuteFlag("PIV_XMLA_LOG_EXECUTE_STAGES", false) || timings == nil {
		return
	}
	compact := strings.Join(strings.Fields(statement), " ")
	if len(compact) > 1000 {
		compact = compact[:1000] + "...<truncated>"
	}
	format := strings.ToLower(strings.TrimSpace(req.Format))
	if format == "" {
		format = "native"
	}
	log.Printf(
		"XMLA execute_detail format=%s layout=%s axis_tuples=%s row_display=%s data_limit=%s cell_eval=%s visible_cell_eval=%s full_cell_eval=%s others_aggregate=%s render_write=%s axis0_full=%d axis0_visible=%d axis1_full=%d axis1_visible=%d data_limit_axis=%s hidden_tuples=%d data_limit_fast=%t mdx=%s",
		format,
		roundStage(timings.LayoutTotal),
		roundStage(timings.AxisTupleBuild),
		roundStage(timings.RowDisplayInfo),
		roundStage(timings.DataLimitApply),
		roundStage(timings.CellEval),
		roundStage(timings.VisibleCellEval),
		roundStage(timings.FullCellEval),
		roundStage(timings.OthersAggregate),
		roundStage(renderWriteElapsed),
		timings.Axis0Full,
		timings.Axis0Visible,
		timings.Axis1Full,
		timings.Axis1Visible,
		timings.DataLimitAxis,
		timings.HiddenTuples,
		timings.DataLimitFast,
		compact,
	)
}

func roundStage(d time.Duration) time.Duration {
	return d.Round(time.Millisecond)
}

func envExecuteFlag(name string, fallback bool) bool {
	raw := strings.TrimSpace(strings.ToLower(os.Getenv(name)))
	if raw == "" {
		return fallback
	}
	switch raw {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}
