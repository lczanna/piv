package xmla

import (
	"container/list"
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"

	"piv/internal/mdx"
	"piv/internal/model"
	"piv/internal/sql"
	"piv/internal/xmla/discover"
	"piv/internal/xmla/execute"
	"piv/internal/xmla/soap"
)

// Dispatcher routes XMLA SOAP requests to Discover/Execute handlers.
type Dispatcher struct {
	Config *model.CatalogConfig

	Discover *discover.Handler
	Execute  *execute.Handler

	sessionMu sync.RWMutex
	sessions  map[string]bool

	cacheMu      sync.Mutex
	cacheSize    int
	cacheOrder   *list.List
	pinnedCache  map[string][]byte
	cachePinBase bool
	// Streaming-aware cache policy parity with Python app:
	// when streaming is enabled and stream-cache is disabled,
	// large payloads at/above threshold are not inserted into execute cache.
	streamingEnabled   bool
	streamingMinBytes  int
	streamCache        bool
	executeCache       map[string]*list.Element
	discoverCacheSize  int
	discoverCacheMu    sync.Mutex
	discoverCacheOrder *list.List
	discoverCache      map[string]*list.Element

	prewarmEnabled         bool
	prewarmMaxCandidates   int
	prewarmMembersPerAxis  int
	prewarmMaxPayloadBytes int
	prewarmThreads         int
	prewarmSem             chan struct{}
	prewarmMu              sync.Mutex
	prewarmInFlight        map[uint64]struct{}

	executeResponseBytes *executeResponseByteCache
}

// NewDispatcher constructs a dispatcher with shared backend.
func NewDispatcher(config *model.CatalogConfig, backend sql.Backend) *Dispatcher {
	cacheSize := envInt("PIV_EXECUTE_CACHE_SIZE", 8)
	if cacheSize < 0 {
		cacheSize = 0
	}
	prewarmMaxCandidates := envInt("PIV_EXECUTE_PREWARM_MAX_CANDIDATES", 6)
	if prewarmMaxCandidates < 0 {
		prewarmMaxCandidates = 0
	}
	prewarmMembersPerAxis := envInt("PIV_EXECUTE_PREWARM_MEMBERS_PER_AXIS", 3)
	if prewarmMembersPerAxis < 1 {
		prewarmMembersPerAxis = 1
	}
	prewarmThreads := envInt("PIV_EXECUTE_PREWARM_THREADS", 2)
	if prewarmThreads < 1 {
		prewarmThreads = 1
	}

	return &Dispatcher{
		Config:   config,
		Discover: discover.NewHandler(config, backend),
		Execute:  execute.NewHandler(config, backend),
		sessions: map[string]bool{},

		cacheSize:          cacheSize,
		cacheOrder:         list.New(),
		pinnedCache:        map[string][]byte{},
		cachePinBase:       envBool("PIV_EXECUTE_CACHE_PIN_BASE", true),
		streamingEnabled:   envBool("PIV_XMLA_STREAMING_ENABLED", true),
		streamingMinBytes:  envInt("PIV_XMLA_STREAMING_MIN_BYTES", 262144),
		streamCache:        envBool("PIV_EXECUTE_STREAM_CACHE", false),
		executeCache:       map[string]*list.Element{},
		discoverCacheSize:  envInt("PIV_DISCOVER_CACHE_SIZE", 128),
		discoverCacheOrder: list.New(),
		discoverCache:      map[string]*list.Element{},

		prewarmEnabled:         envBool("PIV_EXECUTE_PREWARM_ENABLED", true),
		prewarmMaxCandidates:   prewarmMaxCandidates,
		prewarmMembersPerAxis:  prewarmMembersPerAxis,
		prewarmMaxPayloadBytes: envInt("PIV_EXECUTE_PREWARM_MAX_PAYLOAD_BYTES", 0),
		prewarmThreads:         prewarmThreads,
		prewarmSem:             make(chan struct{}, prewarmThreads),
		prewarmInFlight:        map[uint64]struct{}{},

		executeResponseBytes: newExecuteResponseByteCache(),
	}
}

// PreloadDistinctValues warms discover member caches when a static backend is configured.
func (d *Dispatcher) PreloadDistinctValues() int {
	if d == nil || d.Discover == nil {
		return 0
	}
	return d.Discover.PreloadDistinctValues()
}

// Handle routes a raw SOAP request payload and returns the final SOAP envelope bytes.
func (d *Dispatcher) Handle(payload []byte) ([]byte, error) {
	return d.HandleContext(context.Background(), payload)
}

// HandleContext routes a raw SOAP request payload with caller cancellation.
func (d *Dispatcher) HandleContext(ctx context.Context, payload []byte) ([]byte, error) {
	resp, err := d.HandleEnvelopeContext(ctx, payload)
	if err != nil {
		return nil, err
	}
	return resp.Bytes(), nil
}

// HandleBinaryXML routes a raw SOAP request payload and returns a binary-XML SOAP response when supported.
func (d *Dispatcher) HandleBinaryXML(payload []byte) ([]byte, error) {
	return d.HandleBinaryXMLContext(context.Background(), payload)
}

// HandleBinaryXMLContext is the binary-XML variant of HandleContext.
func (d *Dispatcher) HandleBinaryXMLContext(ctx context.Context, payload []byte) ([]byte, error) {
	req, err := ParseSOAPRequest(payload)
	if err != nil {
		return soap.EncodeTextXMLResponseToBinary(soap.BuildSOAPFault(fmt.Sprintf("invalid XMLA request: %v", err)))
	}
	sessionID := d.resolveSession(req)
	isNative := strings.EqualFold(strings.TrimSpace(req.Format), "native")
	isEmptyExecute := req.IsExecute && strings.TrimSpace(req.Statement) == ""
	if req.IsExecute && (isNative || isEmptyExecute) {
		if oracleBytes, ok := loadBINXMLOracleResponse(req); ok {
			return oracleBytes, nil
		}
		if envBool("PIV_XMLA_BINXML_FORCE_TRANSCODE", false) {
			if envBool("PIV_XMLA_BINXML_DEBUG_EMPTY_EXECUTE", false) && strings.TrimSpace(req.Statement) != "" {
				body := execute.BuildEmptyMDDataSetBody()
				if envBool("PIV_XMLA_BINXML_OMIT_MDDATASET_SCHEMA", false) {
					body = execute.BuildEmptyMDDataSetBodyWithoutSchema()
				}
				return soap.EncodeTextXMLResponseToBinary(soap.BuildEnvelope(body, sessionID))
			}
		} else {
			resp, execErr := d.Execute.HandleBinaryEnvelope(execute.Request{
				Context:    ctx,
				SessionID:  sessionID,
				Statement:  req.Statement,
				Format:     req.Format,
				Properties: req.Properties,
			}, sessionID)
			if execErr == nil {
				return resp, nil
			}
			return soap.EncodeTextXMLResponseToBinary(soap.BuildSOAPFault(execErr.Error()))
		}
	}
	resp, err := d.HandleEnvelopeContext(ctx, payload)
	if err != nil {
		return nil, err
	}
	return soap.EncodeTextXMLResponseToBinary(soap.BuildEnvelope(resp.Body, sessionID))
}

func loadBINXMLOracleResponse(req *ParsedRequest) ([]byte, bool) {
	if req == nil || strings.TrimSpace(req.Statement) == "" {
		return nil, false
	}
	oraclePath := strings.TrimSpace(os.Getenv("PIV_XMLA_BINXML_ORACLE_RESPONSE_PATH"))
	if oraclePath == "" {
		return nil, false
	}
	oracleBytes, err := os.ReadFile(oraclePath)
	if err != nil {
		log.Printf("BINXML oracle read failed path=%s err=%v", oraclePath, err)
		return nil, false
	}
	log.Printf("BINXML oracle injected path=%s bytes=%d", oraclePath, len(oracleBytes))
	return oracleBytes, true
}

// HandleEnvelope routes a raw SOAP request payload and returns a transport-neutral SOAP envelope.
func (d *Dispatcher) HandleEnvelope(payload []byte) (soap.ResponseEnvelope, error) {
	return d.HandleEnvelopeContext(context.Background(), payload)
}

// HandleEnvelopeContext routes a raw SOAP request payload with caller cancellation.
func (d *Dispatcher) HandleEnvelopeContext(ctx context.Context, payload []byte) (soap.ResponseEnvelope, error) {
	req, err := ParseSOAPRequest(payload)
	if err != nil {
		return soap.ResponseEnvelope{Body: soap.BuildSOAPFaultBody(fmt.Sprintf("invalid XMLA request: %v", err))}, nil
	}

	sessionID := d.resolveSession(req)

	if req.IsDiscover {
		// Even a cached schema response can signal a newly selected field.
		if d.prewarmEnabled && d.prewarmMaxCandidates > 0 {
			switch strings.ToUpper(req.RequestType) {
			case "MDSCHEMA_PROPERTIES", "MDSCHEMA_LEVELS", "MDSCHEMA_HIERARCHIES":
				d.Execute.HintDrill(req.Restrictions)
			}
		}
		cacheKey := d.discoverCacheKey(req)
		if cached, ok := d.getCachedDiscover(cacheKey); ok {
			return soap.ResponseEnvelope{Body: cached, SessionID: sessionID}, nil
		}
		resp, err := d.Discover.HandleBody(discover.Request{
			RequestType:  req.RequestType,
			Restrictions: req.Restrictions,
			Properties:   req.Properties,
		})
		if err != nil {
			return soap.ResponseEnvelope{Body: soap.BuildSOAPFaultBody(err.Error())}, nil
		}
		d.setCachedDiscover(cacheKey, resp)
		return soap.ResponseEnvelope{Body: resp, SessionID: sessionID}, nil
	}

	if req.IsExecute {
		// DMV path: Execute SELECT * FROM $system.<rowset> becomes Discover semantics.
		if requestType, whereClause, ok := DetectDMV(req.Statement); ok {
			restrictions := ParseSimpleWhereClause(whereClause)
			resp, err := d.Discover.HandleBody(discover.Request{
				RequestType:  requestType,
				Restrictions: restrictions,
				Properties:   req.Properties,
			})
			if err != nil {
				return soap.ResponseEnvelope{Body: soap.BuildSOAPFaultBody(err.Error())}, nil
			}
			return soap.ResponseEnvelope{Body: renameDiscoverToExecute(resp), SessionID: sessionID}, nil
		}

		// Detail rows are neither reusable aggregate responses nor useful
		// prewarm candidates. Do not retain transaction data in those caches.
		if mdx.IsDrillthrough(req.Statement) {
			body, err := d.Execute.HandleBody(execute.Request{Context: ctx, SessionID: sessionID, Statement: req.Statement, Format: req.Format, Properties: req.Properties})
			if err != nil {
				return soap.ResponseEnvelope{Body: soap.BuildSOAPFaultBody(err.Error())}, nil
			}
			return soap.ResponseEnvelope{Body: body, SessionID: sessionID}, nil
		}
		cacheKey := d.executeCacheKey(req, sessionID)
		if cacheKey != "" {
			if cached, ok := d.getCachedExecute(cacheKey); ok {
				return soap.ResponseEnvelope{Body: cached, SessionID: sessionID}, nil
			}
		}

		out, err := d.Execute.HandleBody(execute.Request{
			Context:    ctx,
			SessionID:  sessionID,
			Statement:  req.Statement,
			Format:     req.Format,
			Properties: req.Properties,
		})
		if err != nil {
			return soap.ResponseEnvelope{Body: soap.BuildSOAPFaultBody(err.Error())}, nil
		}
		if cacheKey != "" && d.shouldCacheExecutePayload(len(out)) {
			d.setCachedExecute(cacheKey, req.Statement, out)
		}
		d.scheduleExecutePrewarm(req, sessionID)
		return soap.ResponseEnvelope{Body: out, SessionID: sessionID}, nil
	}

	return soap.ResponseEnvelope{Body: soap.BuildSOAPFaultBody("Unknown XMLA request (expected Discover or Execute)")}, nil
}
