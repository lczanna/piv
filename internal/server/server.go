package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"piv/internal/xmla"
	"piv/internal/xmla/soap"
)

type xmlaDispatcher interface {
	HandleBinaryXMLContext(context.Context, []byte) ([]byte, error)
	HandleEnvelopeContext(context.Context, []byte) (soap.ResponseEnvelope, error)
	BindNativeExecute(context.Context, []byte) (*xmla.Dispatcher, error)
	InitialPrewarm()
	PreloadDistinctValues() int
}

// Server hosts the XMLA endpoint.
type Server struct {
	Dispatcher xmlaDispatcher
	Addr       string

	streamingEnabled    bool
	streamingMinBytes   int
	streamingChunkBytes int
	precacheDistinct    bool
	maxRequestBytes     int64
	maxResponseBytes    int
	executeSem          chan struct{}
	xpressBlocks        *xpressBlockCache
}

type xmlaRequestLogSummary struct {
	responseCache   string
	action          string
	format          string
	requestType     string
	mdx             string
	emptyStatement  bool
	hasBeginSession bool
	hasSession      bool
}

type xmlaTransportLogSummary struct {
	action               string
	format               string
	requestType          string
	contentType          string
	responseContentType  string
	responseTransport    string
	accept               string
	acceptEncoding       string
	userAgent            string
	transportCapsLegacy  string
	transportCapsMS      string
	transportCapsRequest string
	transportCapsReply   string
}

func xmlaTransportCapsHeaderLegacy(r *http.Request) string {
	if r == nil {
		return ""
	}
	return strings.TrimSpace(r.Header.Get("x-transport-caps-negotiation-flags"))
}

func xmlaTransportCapsHeaderMS(r *http.Request) string {
	if r == nil {
		return ""
	}
	return strings.TrimSpace(r.Header.Get("x-ms-xmlacaps-negotiation-flags"))
}

func xmlaTransportCapsHeader(r *http.Request) string {
	if r == nil {
		return ""
	}
	if value := xmlaTransportCapsHeaderLegacy(r); value != "" {
		return value
	}
	return xmlaTransportCapsHeaderMS(r)
}

// New constructs an HTTP server wrapper.
func New(addr string, dispatcher xmlaDispatcher) *Server {
	streamingEnabled := envBool("PIV_XMLA_STREAMING_ENABLED", true)
	streamingMinBytes := envInt("PIV_XMLA_STREAMING_MIN_BYTES", 262144)
	streamingChunkBytes := 128 * 1024
	if streamingChunkBytes <= 0 {
		streamingChunkBytes = 128 * 1024
	}
	precacheDistinct := envBool("PIV_PRECACHE_DISTINCT_VALUES", false)
	maxRequestBytes := envInt64("PIV_XMLA_MAX_REQUEST_BYTES", 64*1024*1024)
	maxResponseBytes := envInt("PIV_XMLA_MAX_RESPONSE_BYTES", 0)
	maxConcurrentExecute := 1
	var executeSem chan struct{}
	if maxConcurrentExecute > 0 {
		executeSem = make(chan struct{}, maxConcurrentExecute)
	}
	return &Server{
		Dispatcher:          dispatcher,
		Addr:                addr,
		streamingEnabled:    streamingEnabled,
		streamingMinBytes:   streamingMinBytes,
		streamingChunkBytes: streamingChunkBytes,
		precacheDistinct:    precacheDistinct,
		maxRequestBytes:     maxRequestBytes,
		maxResponseBytes:    maxResponseBytes,
		executeSem:          executeSem,
		xpressBlocks:        newXpressBlockCache(xpressBlockCacheMaxBytes),
	}
}

// Start starts the HTTP listener.
func (s *Server) Start() error {
	if s.Dispatcher == nil {
		return fmt.Errorf("server dispatcher is nil")
	}
	if err := validateLocalOnlyListenAddr(s.Addr); err != nil {
		return err
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/xmla", s.handleXMLA)
	mux.HandleFunc("/health", s.handleHealth)
	mux.HandleFunc("/prewarm", s.handlePrewarm)
	handler := localOnlyHandler(mux)

	if s.precacheDistinct {
		s.Dispatcher.PreloadDistinctValues()
	}

	// Warm baseline execute cache in background.
	go s.Dispatcher.InitialPrewarm()

	certFile := strings.TrimSpace(os.Getenv("PIV_XMLA_TLS_CERT_FILE"))
	keyFile := strings.TrimSpace(os.Getenv("PIV_XMLA_TLS_KEY_FILE"))
	if certFile != "" && keyFile != "" {
		tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
		srv := &http.Server{
			Addr:      s.Addr,
			Handler:   handler,
			TLSConfig: tlsCfg,
		}
		log.Printf("XMLA server listening on https://%s/xmla", s.Addr)
		return srv.ListenAndServeTLS(certFile, keyFile)
	}

	return http.ListenAndServe(s.Addr, handler)
}

func (s *Server) handleXMLA(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if err := validateLocalBrowserOrigin(r); err != nil {
		http.Error(w, "Piv only accepts same-machine requests", http.StatusForbidden)
		return
	}
	setCORSHeaders(w, r)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	readStarted := time.Now()
	reader := io.Reader(r.Body)
	if s.maxRequestBytes > 0 {
		reader = http.MaxBytesReader(w, r.Body, s.maxRequestBytes)
	}
	body, err := io.ReadAll(reader)
	readElapsed := time.Since(readStarted)
	if err != nil {
		statusCode := http.StatusBadRequest
		message := "failed to read request body"
		if strings.Contains(strings.ToLower(err.Error()), "request body too large") {
			statusCode = http.StatusRequestEntityTooLarge
			message = "XMLA request body exceeds configured limit"
		}
		s.writePlainXMLAFault(w, statusCode, message)
		return
	}
	if len(body) == 0 {
		w.Header().Set("Content-Type", "text/xml")
		w.WriteHeader(http.StatusOK)
		return
	}
	requestContentType := normalizedTransportContentType(r.Header.Get("Content-Type"))
	maybeDumpRawXMLARequest(r.Header.Get("Content-Type"), body)
	body, err = decodeRequestPayloadForTransport(r.Header.Get("Content-Type"), body)
	if err != nil {
		limit := len(body)
		if limit > 16 {
			limit = 16
		}
		log.Printf("XMLA request decode failed content_type=%s err=%v prefix=% X", compactLogText(r.Header.Get("Content-Type")), err, body[:limit])
		http.Error(w, "failed to decode request body", http.StatusBadRequest)
		return
	}
	logDecodedXMLARequest(r.Header.Get("Content-Type"), body)

	summary := summarizeXMLARequestForLog(body)
	releaseExecute, err := s.acquireExecuteSlot(r.Context(), summary)
	if err != nil {
		s.writePlainXMLAFault(w, http.StatusServiceUnavailable, "XMLA execute concurrency limit reached before request could start")
		return
	}
	defer releaseExecute()
	clientTransportCaps := parseTransportCaps(xmlaTransportCapsHeader(r))
	transportFeatures := loadServerTransportFeatures()
	responseTransport := selectResponseTransport(summary, clientTransportCaps, transportFeatures)
	transportCaps := selectResponseTransportCaps(summary, clientTransportCaps, transportFeatures, responseTransport)
	dispatchStarted := time.Now()
	statusCode := http.StatusOK
	if s.shouldUseNativeExecuteStreaming(summary, responseTransport) {
		handled := s.tryWriteNativeExecuteStream(w, r, summary, len(body), responseTransport, transportCaps, readElapsed, dispatchStarted, started, body)
		if handled {
			return
		}
	}
	var resp []byte
	if (responseTransport == responseTransportBinaryXML || responseTransport == responseTransportBinaryXpress) && summary.action == "execute" && summary.format == "native" {
		selectedResponseTransport := responseTransport
		resp, err = s.Dispatcher.HandleBinaryXMLContext(r.Context(), body)
		dispatchElapsed := time.Since(dispatchStarted)
		if err != nil {
			envelope := soap.ResponseEnvelope{Body: soap.BuildSOAPFaultBody(err.Error())}
			resp = envelope.Bytes()
			statusCode = http.StatusInternalServerError
			responseTransport = responseTransportTextXML
			transportCaps = negotiateTransportCapsWithFeatures(clientTransportCaps, serverTransportFeatures{})
		} else {
			responseTransport, resp, err = encodeBinaryResponseForTransport(responseTransport, resp)
			if err != nil {
				envelope := soap.ResponseEnvelope{Body: soap.BuildSOAPFaultBody(err.Error())}
				resp = envelope.Bytes()
				statusCode = http.StatusInternalServerError
				responseTransport = responseTransportTextXML
				transportCaps = negotiateTransportCapsWithFeatures(clientTransportCaps, serverTransportFeatures{})
			}
		}
		if statusCode == http.StatusOK && selectedResponseTransport == responseTransportBinaryXpress && responseTransport != responseTransportBinaryXpress && !requestUsesBinaryXMLTransport(requestContentType) {
			responseTransport = responseTransportTextXML
			dispatchStarted = time.Now()
		} else {
			if statusCode == http.StatusOK {
				transportCaps = selectResponseTransportCaps(summary, clientTransportCaps, transportFeatures, responseTransport)
			}
			statusCode, responseTransport, transportCaps, resp = s.enforceResponseLimit(statusCode, responseTransport, transportCaps, clientTransportCaps, resp)
			logXMLATransportHeaders(summary, r, transportCaps, responseTransport)
			s.writeTimedXMLAResponse(w, r, summary, len(body), statusCode, responseTransport, transportCaps, resp, readElapsed, dispatchElapsed, started)
			return
		}
	}
	envelope, err := s.Dispatcher.HandleEnvelopeContext(r.Context(), body)
	dispatchElapsed := time.Since(dispatchStarted)
	if err != nil {
		envelope = soap.ResponseEnvelope{Body: soap.BuildSOAPFaultBody(err.Error())}
		statusCode = http.StatusInternalServerError
		responseTransport = responseTransportTextXML
		transportCaps = negotiateTransportCapsWithFeatures(clientTransportCaps, serverTransportFeatures{})
	}
	responseTransport, resp, encodeErr := encodeResponseForTransport(responseTransport, responseEnvelopeBytesForTransport(responseTransport, summary, envelope))
	if encodeErr != nil {
		envelope = soap.ResponseEnvelope{Body: soap.BuildSOAPFaultBody(encodeErr.Error())}
		resp = envelope.Bytes()
		statusCode = http.StatusInternalServerError
		responseTransport = responseTransportTextXML
		transportCaps = negotiateTransportCapsWithFeatures(clientTransportCaps, serverTransportFeatures{})
	}
	if statusCode == http.StatusOK {
		transportCaps = selectResponseTransportCaps(summary, clientTransportCaps, transportFeatures, responseTransport)
	}
	statusCode, responseTransport, transportCaps, resp = s.enforceResponseLimit(statusCode, responseTransport, transportCaps, clientTransportCaps, resp)
	logXMLATransportHeaders(summary, r, transportCaps, responseTransport)
	s.writeTimedXMLAResponse(w, r, summary, len(body), statusCode, responseTransport, transportCaps, resp, readElapsed, dispatchElapsed, started)
}

func requestUsesBinaryXMLTransport(contentType string) bool {
	return contentType == "application/sx" || contentType == "application/sx+xpress"
}

func responseEnvelopeBytesForTransport(mode responseTransportMode, summary xmlaRequestLogSummary, envelope soap.ResponseEnvelope) []byte {
	// Atoti includes the Session header in all binary responses.
	// Previous code stripped it for binary Discover; keep it now to match Atoti.
	return envelope.Bytes()
}

func setXMLAResponseHeaders(w http.ResponseWriter, mode responseTransportMode, transportCaps transportCaps, responseBytes int, streamResponse bool) {
	caps := responseTransportCapsForHeaders(mode, transportCaps).String()
	header := w.Header()
	header.Set("Content-Type", contentTypeForResponseTransport(mode))
	if useServiceStyleBinaryHeaders(mode) {
		clearTransportCapsResponseHeaders(header)
		// Preserve the exact legacy header casing on the wire.
		header["X-Transport-Caps-Negotiation-Flags"] = []string{caps}
		header.Set("Connection", "close")
		header.Del("Content-Length")
		return
	}
	header.Set("x-transport-caps-negotiation-flags", caps)
	header.Set("x-ms-xmlacaps-negotiation-flags", caps)
	if shouldCloseXMLAResponseConnection(mode) {
		header.Set("Connection", "close")
	} else {
		header.Del("Connection")
	}
	if streamResponse {
		header.Del("Content-Length")
		return
	}
	header.Set("Content-Length", strconv.Itoa(responseBytes))
}

func (s *Server) writeTimedXMLAResponse(w http.ResponseWriter, r *http.Request, summary xmlaRequestLogSummary, requestBytes int, statusCode int, mode responseTransportMode, transportCaps transportCaps, resp []byte, readElapsed time.Duration, dispatchElapsed time.Duration, started time.Time) {
	maybeDumpRawXMLAResponse(contentTypeForResponseTransport(mode), resp)
	streamResponse := s.shouldStreamXMLAResponse(resp)
	setXMLAResponseHeaders(w, mode, transportCaps, len(resp), streamResponse)
	if shouldCloseXMLAResponseConnection(mode) {
		r.Close = true
	}
	w.WriteHeader(statusCode)

	writeStarted := time.Now()
	writtenBytes, streamed, writeErr := s.writeXMLAResponse(w, mode, resp, streamResponse)
	writeElapsed := time.Since(writeStarted)
	logXMLAHTTPTiming(summary, requestBytes, statusCode, len(resp), writtenBytes, streamed, readElapsed, dispatchElapsed, writeElapsed, time.Since(started), writeErr)
}

func (s *Server) writeXMLAResponse(w http.ResponseWriter, mode responseTransportMode, resp []byte, streamResponse bool) (int, bool, error) {
	if useServiceStyleBinaryHeaders(mode) {
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
	}
	if streamResponse && len(resp) > 0 {
		chunkBytes := s.streamingChunkBytes
		if chunkBytes <= 0 {
			chunkBytes = 128 * 1024
		}
		written := 0
		for offset := 0; offset < len(resp); offset += chunkBytes {
			end := offset + chunkBytes
			if end > len(resp) {
				end = len(resp)
			}
			n, err := w.Write(resp[offset:end])
			written += n
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			if err != nil {
				return written, true, err
			}
			if n != end-offset {
				return written, true, io.ErrShortWrite
			}
		}
		return written, true, nil
	}
	n, err := w.Write(resp)
	return n, false, err
}

func (s *Server) shouldUseNativeExecuteStreaming(summary xmlaRequestLogSummary, mode responseTransportMode) bool {
	if !s.streamingEnabled || s.maxResponseBytes > 0 {
		return false
	}
	if summary.action != "execute" || summary.format != "native" || summary.emptyStatement {
		return false
	}
	if strings.TrimSpace(os.Getenv("PIV_XMLA_TRANSPORT_ORACLE_RESPONSE_PATH")) != "" ||
		strings.TrimSpace(os.Getenv("PIV_XMLA_DUMP_FIRST_RAW_RESPONSE_PATH")) != "" {
		return false
	}
	if (mode == responseTransportBinaryXML || mode == responseTransportBinaryXpress) && envBool("PIV_XMLA_BINXML_FORCE_TRANSCODE", false) {
		return false
	}
	if (mode == responseTransportTextXpress || mode == responseTransportBinaryXpress) &&
		!binaryAllEnabled() {
		return false
	}
	return true
}

func (s *Server) tryWriteNativeExecuteStream(
	w http.ResponseWriter,
	r *http.Request,
	summary xmlaRequestLogSummary,
	requestBytes int,
	mode responseTransportMode,
	transportCaps transportCaps,
	readElapsed time.Duration,
	dispatchStarted time.Time,
	started time.Time,
	body []byte,
) bool {
	var payloadStream nativeExecutePayloadStream
	var capture *cappedCaptureWriter
	var cachedEnvelope []byte
	fromCache := false
	bound, err := s.Dispatcher.BindNativeExecute(r.Context(), body)
	if err != nil || bound == nil {
		return false
	}
	cached, store := bound.ExecuteResponseCache(body, string(mode))
	if cached != nil {
		cachedEnvelope = cached
		// The cached uncompressed envelope (already patched to this request's
		// session) replays through the normal transport pipeline below, so a
		// hit skips planning, SQL, and rendering and only re-runs compression.
		payloadStream = replayEnvelopeStream{payload: cached}
		fromCache = true
	} else {
		preferBinaryStream := mode == responseTransportBinaryXML || mode == responseTransportBinaryXpress
		stream, ok, err := bound.PrepareNativeExecuteStreamContext(r.Context(), body, preferBinaryStream)
		if !ok || err != nil {
			return false
		}
		payloadStream = stream
		if store != nil {
			capture = newCappedCaptureWriter(io.Discard, executeResponseByteCaptureLimit())
			payloadStream = captureEnvelopeStream{inner: stream, capture: capture}
		}
	}
	dispatchElapsed := time.Since(dispatchStarted)
	statusCode := http.StatusOK

	logXMLATransportHeaders(summary, r, transportCaps, mode)
	writeProfile := &streamWriteProfile{}
	switch {
	case fromCache:
		summary.responseCache = "hit"
	case store != nil:
		summary.responseCache = "miss"
	default:
		summary.responseCache = "bypass"
	}
	counter := &countingWriter{w: &profiledWriter{w: w, elapsed: &writeProfile.socketWrite}}
	writePayload, setupErr := s.prepareNativeExecuteStreamPayload(counter, mode, payloadStream, writeProfile)
	if setupErr != nil {
		return false
	}
	if fromCache && isXpressResponseMode(mode) && s.xpressBlocks != nil && xpressBlockCacheUsable() {
		// Replays differ from the stored envelope only in the session GUID,
		// so reuse every compressed block except the one(s) it touched.
		writePayload = func() error {
			return s.xpressBlocks.writeStream(counter, cachedEnvelope, writeProfile)
		}
	}

	setXMLAResponseHeaders(w, mode, transportCaps, 0, true)
	if shouldCloseXMLAResponseConnection(mode) {
		r.Close = true
	}
	w.WriteHeader(statusCode)
	if useServiceStyleBinaryHeaders(mode) {
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
	}

	writeStarted := time.Now()
	writeErr := writePayload()
	writeElapsed := time.Since(writeStarted)
	if writeErr == nil && !fromCache && capture != nil {
		if envelope, ok := capture.bytes(); ok {
			store(envelope)
			if isXpressResponseMode(mode) && s.xpressBlocks != nil && xpressBlockCacheUsable() {
				go s.xpressBlocks.warm(envelope)
			}
		}
	}
	logXMLAHTTPTiming(summary, requestBytes, statusCode, counter.n, counter.n, true, readElapsed, dispatchElapsed, writeElapsed, time.Since(started), writeErr)
	logXMLAHTTPStreamDetail(summary, mode, writeElapsed, *writeProfile)
	return true
}

// nativeExecutePayloadStream is the writer contract shared by freshly prepared
// Execute streams, the capture wrapper, and cached envelope replays.
type nativeExecutePayloadStream interface {
	WriteTextEnvelopeTo(io.Writer) error
	WriteBinaryEnvelopeTo(io.Writer) error
}

// captureEnvelopeStream tees the uncompressed envelope into a bounded buffer
// while the transport pipeline consumes it, so successful responses can be
// stored for replay.
type captureEnvelopeStream struct {
	inner   nativeExecutePayloadStream
	capture *cappedCaptureWriter
}

func (s captureEnvelopeStream) WriteTextEnvelopeTo(w io.Writer) error {
	return s.inner.WriteTextEnvelopeTo(io.MultiWriter(w, s.capture))
}

func (s captureEnvelopeStream) WriteBinaryEnvelopeTo(w io.Writer) error {
	return s.inner.WriteBinaryEnvelopeTo(io.MultiWriter(w, s.capture))
}

// replayEnvelopeStream feeds a cached uncompressed envelope back through the
// transport pipeline.
type replayEnvelopeStream struct {
	payload []byte
}

func (s replayEnvelopeStream) WriteTextEnvelopeTo(w io.Writer) error {
	_, err := w.Write(s.payload)
	return err
}

func (s replayEnvelopeStream) WriteBinaryEnvelopeTo(w io.Writer) error {
	_, err := w.Write(s.payload)
	return err
}

func isXpressResponseMode(mode responseTransportMode) bool {
	return mode == responseTransportTextXpress || mode == responseTransportBinaryXpress
}

func executeResponseByteCaptureLimit() int {
	if !envBool("PIV_XMLA_EXECUTE_RESPONSE_BYTE_CACHE", true) {
		return 0
	}
	return envInt("PIV_XMLA_EXECUTE_RESPONSE_BYTE_CACHE_MAX_ENTRY_BYTES", 32*1024*1024)
}

// cappedCaptureWriter tees writes into a bounded buffer; once the limit is
// exceeded it stops buffering and reports no captured bytes.
type cappedCaptureWriter struct {
	w        io.Writer
	buf      []byte
	limit    int
	overflow bool
}

func newCappedCaptureWriter(w io.Writer, limit int) *cappedCaptureWriter {
	return &cappedCaptureWriter{w: w, limit: limit, overflow: limit <= 0}
}

func (c *cappedCaptureWriter) Write(p []byte) (int, error) {
	if !c.overflow {
		if len(c.buf)+len(p) > c.limit {
			c.overflow = true
			c.buf = nil
		} else {
			c.buf = append(c.buf, p...)
		}
	}
	return c.w.Write(p)
}

func (c *cappedCaptureWriter) bytes() ([]byte, bool) {
	if c.overflow || len(c.buf) == 0 {
		return nil, false
	}
	return c.buf, true
}

// prewarmer is implemented by dispatchers that can start loading a source
// file ahead of Excel's first request (the file-backed tray dispatcher).
type prewarmer interface {
	Prewarm(path string) error
}

// handlePrewarm accepts POST {"path": "C:\data\file.csv"} and starts
// loading that file in the background. `piv open` calls it right before
// launching Excel so CSV conversion overlaps with Excel's startup.
func (s *Server) handlePrewarm(w http.ResponseWriter, r *http.Request) {
	if err := validateLocalBrowserOrigin(r); err != nil {
		http.Error(w, "Piv only accepts same-machine requests", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// Requiring a JSON content type keeps this out of reach of HTML form
	// posts, which cannot set it without a CORS preflight.
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type"))), "application/json") {
		http.Error(w, "expected application/json", http.StatusUnsupportedMediaType)
		return
	}
	warmer, ok := s.Dispatcher.(prewarmer)
	if !ok {
		w.WriteHeader(http.StatusNotImplemented)
		return
	}
	var request struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&request); err != nil || strings.TrimSpace(request.Path) == "" {
		http.Error(w, "expected {\"path\": ...}", http.StatusBadRequest)
		return
	}
	if err := warmer.Prewarm(request.Path); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := validateLocalBrowserOrigin(r); err != nil {
		http.Error(w, "Piv only accepts same-machine requests", http.StatusForbidden)
		return
	}
	setCORSHeaders(w, r)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(fmt.Sprintf(`{"status":"ok","pid":%d}`, os.Getpid())))
}

func (s *Server) prepareNativeExecuteStreamPayload(w io.Writer, mode responseTransportMode, stream interface {
	WriteTextEnvelopeTo(io.Writer) error
	WriteBinaryEnvelopeTo(io.Writer) error
}, profile ...*streamWriteProfile) (func() error, error) {
	var writeProfile *streamWriteProfile
	if len(profile) > 0 {
		writeProfile = profile[0]
	}
	switch mode {
	case responseTransportTextXML:
		return func() error { return stream.WriteTextEnvelopeTo(w) }, nil
	case responseTransportBinaryXML:
		return func() error { return stream.WriteBinaryEnvelopeTo(w) }, nil
	case responseTransportTextXpress:
		return prepareXpressNativeExecuteStreamPayload(w, writeProfile, stream.WriteTextEnvelopeTo)
	case responseTransportBinaryXpress:
		return prepareXpressNativeExecuteStreamPayload(w, writeProfile, stream.WriteBinaryEnvelopeTo)
	default:
		return func() error { return stream.WriteTextEnvelopeTo(w) }, nil
	}
}

func prepareXpressNativeExecuteStreamPayload(
	w io.Writer,
	writeProfile *streamWriteProfile,
	writeEnvelope func(io.Writer) error,
) (func() error, error) {
	if err := validateXpressStreamWriterSetup(); err != nil {
		return nil, err
	}
	return func() error {
		return writePipelinedXpressNativeExecuteStreamPayload(w, writeProfile, writeEnvelope)
	}, nil
}

func validateXpressStreamWriterSetup() error {
	xw, err := newXpressStreamWriter(io.Discard)
	if err != nil {
		return err
	}
	return xw.Close()
}

func writePipelinedXpressNativeExecuteStreamPayload(
	w io.Writer,
	writeProfile *streamWriteProfile,
	writeEnvelope func(io.Writer) error,
) error {
	const queueDepth = 8
	const chunkBytes = 64 * 1024
	const socketChunkBytes = 8 * 1024 * 1024
	socketPipe := newCoalescingAsyncWriter(w, queueDepth, socketChunkBytes)
	xw, err := newXpressStreamWriter(socketPipe)
	if err != nil {
		_ = socketPipe.Close()
		_ = socketPipe.Wait()
		return err
	}
	inputPipe := newAsyncWriter(xw, queueDepth, chunkBytes)

	streamErr := writeEnvelope(inputPipe)
	inputCloseErr := inputPipe.Close()
	inputErr := inputPipe.Wait()
	xpressCloseErr := xw.Close()
	if writeProfile != nil {
		writeProfile.addXpressStats(xw.Stats())
	}
	socketCloseErr := socketPipe.Close()
	socketErr := socketPipe.Wait()
	if writeProfile != nil {
		writeProfile.addXpressStats(xw.Stats())
	}
	return firstError(streamErr, inputCloseErr, inputErr, xpressCloseErr, socketCloseErr, socketErr)
}

func firstError(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) writeNativeExecuteStreamPayload(w io.Writer, mode responseTransportMode, stream interface {
	WriteTextEnvelopeTo(io.Writer) error
	WriteBinaryEnvelopeTo(io.Writer) error
}) error {
	writePayload, err := s.prepareNativeExecuteStreamPayload(w, mode, stream)
	if err != nil {
		return err
	}
	return writePayload()
}

type streamWriteProfile struct {
	socketWrite    time.Duration
	xpressCompress time.Duration
	xpressChunks   int
	xpressInput    int
	xpressOutput   int
}

func (p *streamWriteProfile) addXpressStats(stats xpressStreamStats) {
	if p == nil {
		return
	}
	p.xpressCompress = stats.CompressElapsed
	p.xpressChunks = stats.Chunks
	p.xpressInput = stats.InputBytes
	p.xpressOutput = stats.OutputBytes
}

type profiledWriter struct {
	w       io.Writer
	elapsed *time.Duration
}

func (w *profiledWriter) Write(p []byte) (int, error) {
	started := time.Now()
	n, err := w.w.Write(p)
	if w.elapsed != nil {
		*w.elapsed += time.Since(started)
	}
	return n, err
}

type countingWriter struct {
	w io.Writer
	n int
}

func (w *countingWriter) Write(p []byte) (int, error) {
	n, err := w.w.Write(p)
	w.n += n
	return n, err
}

func (s *Server) shouldStreamXMLAResponse(resp []byte) bool {
	if !s.streamingEnabled || len(resp) == 0 {
		return false
	}
	if s.streamingMinBytes <= 0 {
		return true
	}
	return len(resp) >= s.streamingMinBytes
}

func (s *Server) enforceResponseLimit(statusCode int, mode responseTransportMode, caps transportCaps, clientCaps transportCaps, resp []byte) (int, responseTransportMode, transportCaps, []byte) {
	if statusCode != http.StatusOK || s.maxResponseBytes <= 0 || len(resp) <= s.maxResponseBytes {
		return statusCode, mode, caps, resp
	}
	envelope := soap.ResponseEnvelope{Body: soap.BuildSOAPFaultBody("XMLA response body exceeds configured limit")}
	return http.StatusRequestEntityTooLarge,
		responseTransportTextXML,
		negotiateTransportCapsWithFeatures(clientCaps, serverTransportFeatures{}),
		envelope.Bytes()
}

func (s *Server) writePlainXMLAFault(w http.ResponseWriter, statusCode int, message string) {
	resp := soap.ResponseEnvelope{Body: soap.BuildSOAPFaultBody(message)}.Bytes()
	caps := negotiateTransportCapsWithFeatures(transportCaps{}, serverTransportFeatures{})
	setXMLAResponseHeaders(w, responseTransportTextXML, caps, len(resp), false)
	w.WriteHeader(statusCode)
	_, _ = w.Write(resp)
}

func (s *Server) acquireExecuteSlot(ctx context.Context, summary xmlaRequestLogSummary) (func(), error) {
	if s.executeSem == nil || summary.action != "execute" {
		return func() {}, nil
	}
	select {
	case s.executeSem <- struct{}{}:
		return func() { <-s.executeSem }, nil
	case <-ctx.Done():
		return func() {}, ctx.Err()
	}
}

func clearTransportCapsResponseHeaders(header http.Header) {
	for _, key := range []string{
		"x-transport-caps-negotiation-flags",
		"X-Transport-Caps-Negotiation-Flags",
		"x-ms-xmlacaps-negotiation-flags",
		"X-Ms-Xmlacaps-Negotiation-Flags",
		"X-MS-XmlaCaps-Negotiation-Flags",
	} {
		delete(header, key)
	}
}

func useServiceStyleBinaryHeaders(mode responseTransportMode) bool {
	return mode == responseTransportBinaryXML || mode == responseTransportBinaryXpress
}

func shouldCloseXMLAResponseConnection(mode responseTransportMode) bool {
	if useServiceStyleBinaryHeaders(mode) {
		return true
	}
	return envBool("PIV_XMLA_FORCE_CONNECTION_CLOSE_ALL", false)
}

func summarizeXMLARequestForLog(payload []byte) xmlaRequestLogSummary {
	req, err := xmla.ParseSOAPRequest(payload)
	if err != nil || req == nil {
		return xmlaRequestLogSummary{action: "unknown"}
	}
	if req.IsExecute {
		format := strings.ToLower(strings.TrimSpace(req.Format))
		if format == "" {
			format = "native"
		}
		return xmlaRequestLogSummary{
			action:          "execute",
			format:          format,
			mdx:             compactLogText(req.Statement),
			emptyStatement:  strings.TrimSpace(req.Statement) == "",
			hasBeginSession: req.HasBeginSession,
			hasSession:      strings.TrimSpace(req.SessionID) != "",
		}
	}
	if req.IsDiscover {
		return xmlaRequestLogSummary{
			action:          "discover",
			requestType:     compactLogText(req.RequestType),
			hasBeginSession: req.HasBeginSession,
			hasSession:      strings.TrimSpace(req.SessionID) != "",
		}
	}
	return xmlaRequestLogSummary{action: "unknown"}
}

func logXMLAHTTPTiming(summary xmlaRequestLogSummary, requestBytes int, statusCode int, responseBytes int, writtenBytes int, streamed bool, readElapsed time.Duration, dispatchElapsed time.Duration, writeElapsed time.Duration, totalElapsed time.Duration, writeErr error) {
	if !envBool("PIV_XMLA_LOG_HTTP_TIMING", false) {
		return
	}
	action := summary.action
	if action == "" {
		action = "unknown"
	}
	var b strings.Builder
	b.Grow(256 + len(summary.mdx) + len(summary.requestType))
	b.WriteString("XMLA http action=")
	b.WriteString(action)
	if summary.format != "" {
		b.WriteString(" format=")
		b.WriteString(summary.format)
	}
	if summary.requestType != "" {
		b.WriteString(" request_type=")
		b.WriteString(summary.requestType)
	}
	b.WriteString(" status=")
	b.WriteString(strconv.Itoa(statusCode))
	if summary.responseCache != "" {
		b.WriteString(" response_cache=")
		b.WriteString(summary.responseCache)
	}
	b.WriteString(" request_bytes=")
	b.WriteString(strconv.Itoa(requestBytes))
	b.WriteString(" response_bytes=")
	b.WriteString(strconv.Itoa(responseBytes))
	b.WriteString(" written_bytes=")
	b.WriteString(strconv.Itoa(writtenBytes))
	b.WriteString(" streamed=")
	if streamed {
		b.WriteString("1")
	} else {
		b.WriteString("0")
	}
	b.WriteString(" read=")
	b.WriteString(roundHTTPStage(readElapsed).String())
	b.WriteString(" dispatch=")
	b.WriteString(roundHTTPStage(dispatchElapsed).String())
	b.WriteString(" write=")
	b.WriteString(roundHTTPStage(writeElapsed).String())
	b.WriteString(" total=")
	b.WriteString(roundHTTPStage(totalElapsed).String())
	// Correlate individual HTTP requests with the client's Excel action.
	b.WriteString(" start_us=")
	b.WriteString(strconv.FormatInt(time.Now().Add(-totalElapsed).UnixMicro(), 10))
	b.WriteString(" elapsed_us=")
	b.WriteString(strconv.FormatInt(totalElapsed.Microseconds(), 10))
	if writeErr != nil {
		b.WriteString(" write_err=")
		b.WriteString(writeErr.Error())
	}
	if summary.mdx != "" {
		b.WriteString(" mdx=")
		b.WriteString(summary.mdx)
	}
	log.Print(b.String())
}

func logXMLAHTTPStreamDetail(summary xmlaRequestLogSummary, mode responseTransportMode, writeElapsed time.Duration, profile streamWriteProfile) {
	if !envBool("PIV_XMLA_LOG_HTTP_TIMING", false) || summary.action != "execute" {
		return
	}
	encodeElapsed := writeElapsed - profile.socketWrite - profile.xpressCompress
	if encodeElapsed < 0 {
		encodeElapsed = 0
	}
	format := summary.format
	if format == "" {
		format = "native"
	}
	log.Printf(
		"XMLA http_stream_detail action=%s format=%s mode=%s write=%s encode_or_buffer=%s xpress_compress=%s socket_write=%s xpress_chunks=%d xpress_input_bytes=%d xpress_output_bytes=%d mdx=%s",
		summary.action,
		format,
		mode,
		roundHTTPStage(writeElapsed),
		roundHTTPStage(encodeElapsed),
		roundHTTPStage(profile.xpressCompress),
		roundHTTPStage(profile.socketWrite),
		profile.xpressChunks,
		profile.xpressInput,
		profile.xpressOutput,
		summary.mdx,
	)
}

func logXMLATransportHeaders(summary xmlaRequestLogSummary, r *http.Request, negotiatedCaps transportCaps, responseTransport responseTransportMode) {
	if !envBool("PIV_XMLA_LOG_TRANSPORT_HEADERS", false) {
		return
	}
	if r == nil {
		return
	}
	entry := xmlaTransportLogSummary{
		action:               summary.action,
		format:               summary.format,
		requestType:          summary.requestType,
		contentType:          compactLogText(r.Header.Get("Content-Type")),
		responseContentType:  compactLogText(contentTypeForResponseTransport(responseTransport)),
		responseTransport:    string(responseTransport),
		accept:               compactLogText(r.Header.Get("Accept")),
		acceptEncoding:       compactLogText(r.Header.Get("Accept-Encoding")),
		userAgent:            compactLogText(r.Header.Get("User-Agent")),
		transportCapsLegacy:  compactLogText(xmlaTransportCapsHeaderLegacy(r)),
		transportCapsMS:      compactLogText(xmlaTransportCapsHeaderMS(r)),
		transportCapsRequest: compactLogText(xmlaTransportCapsHeader(r)),
		transportCapsReply:   compactLogText(responseTransportCapsForHeaders(responseTransport, negotiatedCaps).String()),
	}
	var b strings.Builder
	b.Grow(256)
	b.WriteString("XMLA transport action=")
	if entry.action == "" {
		b.WriteString("unknown")
	} else {
		b.WriteString(entry.action)
	}
	if entry.format != "" {
		b.WriteString(" format=")
		b.WriteString(entry.format)
	}
	if entry.requestType != "" {
		b.WriteString(" request_type=")
		b.WriteString(entry.requestType)
	}
	if entry.contentType != "" {
		b.WriteString(" content_type=")
		b.WriteString(entry.contentType)
	}
	if entry.responseContentType != "" {
		b.WriteString(" response_content_type=")
		b.WriteString(entry.responseContentType)
	}
	if entry.responseTransport != "" {
		b.WriteString(" response_transport=")
		b.WriteString(entry.responseTransport)
	}
	if entry.accept != "" {
		b.WriteString(" accept=")
		b.WriteString(entry.accept)
	}
	if entry.acceptEncoding != "" {
		b.WriteString(" accept_encoding=")
		b.WriteString(entry.acceptEncoding)
	}
	if entry.userAgent != "" {
		b.WriteString(" user_agent=")
		b.WriteString(entry.userAgent)
	}
	if entry.transportCapsLegacy != "" {
		b.WriteString(" request_caps_transport=")
		b.WriteString(entry.transportCapsLegacy)
	}
	if entry.transportCapsMS != "" {
		b.WriteString(" request_caps_ms=")
		b.WriteString(entry.transportCapsMS)
	}
	if entry.transportCapsRequest != "" {
		b.WriteString(" request_caps=")
		b.WriteString(entry.transportCapsRequest)
	}
	if entry.transportCapsReply != "" {
		b.WriteString(" response_caps=")
		b.WriteString(entry.transportCapsReply)
	}
	log.Print(b.String())
}

func compactLogText(value string) string {
	compact := strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
	if len(compact) > 1000 {
		return compact[:1000] + "...<truncated>"
	}
	return compact
}

func logDecodedXMLARequest(contentType string, payload []byte) {
	if !envBool("PIV_XMLA_LOG_DECODED_REQUESTS", false) {
		return
	}
	normalizedContentType := normalizedTransportContentType(contentType)
	text := strings.TrimSpace(string(payload))
	if len(text) > 4000 {
		text = text[:4000] + "...<truncated>"
	}
	log.Printf("XMLA decoded request content_type=%s normalized_content_type=%s payload=%s", compactLogText(contentType), normalizedContentType, text)
}

func maybeDumpRawXMLARequest(contentType string, payload []byte) {
	path := strings.TrimSpace(os.Getenv("PIV_XMLA_DUMP_FIRST_RAW_REQUEST_PATH"))
	if path == "" || len(payload) == 0 {
		return
	}
	switch normalizedTransportContentType(contentType) {
	case "application/sx", "application/sx+xpress", "application/xml+xpress":
	default:
		return
	}
	if _, err := os.Stat(path); err == nil {
		return
	} else if !os.IsNotExist(err) {
		log.Printf("XMLA raw request dump stat failed path=%s err=%v", path, err)
		return
	}
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		log.Printf("XMLA raw request dump write failed path=%s err=%v", path, err)
		return
	}
	log.Printf(
		"XMLA dumped raw request content_type=%s bytes=%d path=%s",
		compactLogText(contentType),
		len(payload),
		path,
	)
}

func maybeDumpRawXMLAResponse(contentType string, payload []byte) {
	path := strings.TrimSpace(os.Getenv("PIV_XMLA_DUMP_FIRST_RAW_RESPONSE_PATH"))
	if path == "" || len(payload) == 0 {
		return
	}
	switch normalizedTransportContentType(contentType) {
	case "application/sx", "application/sx+xpress", "application/xml+xpress":
	default:
		return
	}
	if _, err := os.Stat(path); err == nil {
		return
	} else if !os.IsNotExist(err) {
		log.Printf("XMLA raw response dump stat failed path=%s err=%v", path, err)
		return
	}
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		log.Printf("XMLA raw response dump write failed path=%s err=%v", path, err)
		return
	}
	log.Printf(
		"XMLA dumped raw response content_type=%s bytes=%d path=%s",
		compactLogText(contentType),
		len(payload),
		path,
	)
}

func roundHTTPStage(d time.Duration) time.Duration {
	return d.Round(time.Millisecond)
}
