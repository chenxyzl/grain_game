package traceid

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	spanByteLen              = 8
	w3cTraceVersion          = "00"
	w3cTraceIDHexLen         = 32
	w3cSpanIDHexLen          = 16
	w3cFlagsHexLen           = 2
	w3cTraceparentParts      = 4
	w3cFlagsSampled          = "01"
	w3cFlagsUnsampled        = "00"
	w3cSampledBitMask        = 0x01
	defaultServiceNamespace  = "grain_game"
	defaultUnknownService    = "unknown"
	otlpAttrServiceName      = "service.name"
	otlpAttrServiceNamespace = "service.namespace"
	otlpContentTypeJSON      = "application/json"
	otlpHTTPStatusMinOK      = 200
	otlpHTTPStatusMaxOK      = 300
	defaultSampleRate        = 1.0
	defaultOTLPQueueSize     = 1024
	defaultOTLPBatchSize     = 64
	defaultOTLPFlushInterval = 2 * time.Second
	defaultOTLPHTTPTimeout   = 3 * time.Second
	otlpStatusOK             = 1
	otlpStatusError          = 2
	otlpSpanKindServer       = 2
)

// TraceContext represents a W3C Trace Context (traceparent) carried across Gate -> Game -> World -> DB.
type TraceContext struct {
	TraceID      string
	SpanID       string
	ParentSpanID string
	Sampled      bool
}

// NewSpanID generates a random 16-hex-character (64-bit) W3C SpanID.
func NewSpanID() string {
	var raw [spanByteLen]byte
	_, _ = rand.Read(raw[:])
	return hex.EncodeToString(raw[:])
}

// FormatTraceparent encodes tc as a W3C traceparent header ("00-<traceId>-<spanId>-01").
func FormatTraceparent(tc TraceContext) string {
	flags := w3cFlagsUnsampled
	if tc.Sampled {
		flags = w3cFlagsSampled
	}
	sid := tc.SpanID
	if sid == "" {
		sid = NewSpanID()
	}
	return fmt.Sprintf("%s-%s-%s-%s", w3cTraceVersion, tc.TraceID, sid, flags)
}

// ParseTraceparent parses a W3C traceparent header into TraceContext.
func ParseTraceparent(header string) (TraceContext, bool) {
	parts := strings.Split(strings.TrimSpace(header), "-")
	if len(parts) != w3cTraceparentParts || parts[0] != w3cTraceVersion ||
		len(parts[1]) != w3cTraceIDHexLen || len(parts[2]) != w3cSpanIDHexLen || len(parts[3]) != w3cFlagsHexLen {
		return TraceContext{}, false
	}
	flags, err := strconv.ParseUint(parts[3], 16, 8)
	if err != nil {
		return TraceContext{}, false
	}
	return TraceContext{
		TraceID: parts[1],
		SpanID:  parts[2],
		Sampled: flags&w3cSampledBitMask != 0,
	}, true
}

// OTLPSpanRecord is one completed cross-service span ready for OTLP/JSON export.
type OTLPSpanRecord struct {
	TraceID      string
	SpanID       string
	ParentSpanID string
	Service      string
	Name         string
	StartNano    int64
	EndNano      int64
	ErrMsg       string
}

// OTLPExporterOptions configures the asynchronous non-blocking OTLP/HTTP JSON trace exporter.
type OTLPExporterOptions struct {
	Endpoint         string
	ServiceNamespace string
	SampleRate       float64 // Deterministic head-based sampling ratio in [0, 1]; <=0 defaults to 1.0 unless SampleRateSet is true
	SampleRateSet    bool
	QueueSize        int
	BatchSize        int
	FlushInterval    time.Duration
	Client           *http.Client
	OnExported       func(count int)
}

// OTLPExporter batches spans asynchronously and POSTs standard OpenTelemetry OTLP/JSON
// ExportTraceServiceRequest payloads to /v1/traces without ever blocking business actors.
type OTLPExporter struct {
	endpoint         string
	serviceNamespace string
	sampleRate       float64
	batchSize        int
	flushInterval    time.Duration
	client           *http.Client
	onExported       func(count int)
	ch               chan OTLPSpanRecord
	dropped          atomic.Uint64
	sampledOut       atomic.Uint64
	exported         atomic.Uint64
	stop             chan struct{}
	done             chan struct{}
}

func NewOTLPExporter(opts OTLPExporterOptions) *OTLPExporter {
	qSize := opts.QueueSize
	if qSize <= 0 {
		qSize = defaultOTLPQueueSize
	}
	bSize := opts.BatchSize
	if bSize <= 0 {
		bSize = defaultOTLPBatchSize
	}
	flush := opts.FlushInterval
	if flush <= 0 {
		flush = defaultOTLPFlushInterval
	}
	client := opts.Client
	if client == nil {
		client = &http.Client{Timeout: defaultOTLPHTTPTimeout}
	}
	ns := opts.ServiceNamespace
	if ns == "" {
		ns = defaultServiceNamespace
	}
	sr := opts.SampleRate
	if !opts.SampleRateSet && sr <= 0 {
		sr = defaultSampleRate
	}
	if sr < 0 {
		sr = 0
	} else if sr > defaultSampleRate {
		sr = defaultSampleRate
	}
	e := &OTLPExporter{
		endpoint:         strings.TrimRight(strings.TrimSpace(opts.Endpoint), "/"),
		serviceNamespace: ns,
		sampleRate:       sr,
		batchSize:        bSize,
		flushInterval:    flush,
		client:           client,
		onExported:       opts.OnExported,
		ch:               make(chan OTLPSpanRecord, qSize),
		stop:             make(chan struct{}),
		done:             make(chan struct{}),
	}
	go e.loop()
	return e
}

// shouldSample performs deterministic head-based sampling keyed by TraceID so every hop
// of a cross-service request makes the exact same sampling decision.
func (e *OTLPExporter) shouldSample(traceID string) bool {
	if e.sampleRate >= defaultSampleRate {
		return true
	}
	if e.sampleRate <= 0 {
		return false
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(traceID))
	ratio := float64(h.Sum64()) / float64(math.MaxUint64)
	return ratio < e.sampleRate
}

// Enqueue submits a span non-blockingly; applies deterministic TraceID sampling and drops gracefully if saturated.
func (e *OTLPExporter) Enqueue(sp OTLPSpanRecord) bool {
	if e == nil || e.endpoint == "" {
		return false
	}
	if sp.TraceID == "" {
		sp.TraceID = New()
	}
	if !e.shouldSample(sp.TraceID) {
		e.sampledOut.Add(1)
		return false
	}
	if sp.SpanID == "" {
		sp.SpanID = NewSpanID()
	}
	select {
	case e.ch <- sp:
		return true
	default:
		e.dropped.Add(1)
		return false
	}
}

// Hook adapts OTLPExporter to traceid.SetSpanHook for zero-boilerplate full-cluster tracing.
func (e *OTLPExporter) Hook() SpanHook {
	return func(service, op, traceID string, dur time.Duration, err error) {
		end := time.Now().UTC()
		start := end.Add(-dur)
		var errMsg string
		if err != nil {
			errMsg = err.Error()
		}
		e.Enqueue(OTLPSpanRecord{
			TraceID:   traceID,
			SpanID:    NewSpanID(),
			Service:   service,
			Name:      op,
			StartNano: start.UnixNano(),
			EndNano:   end.UnixNano(),
			ErrMsg:    errMsg,
		})
	}
}

func (e *OTLPExporter) ExportedCount() uint64   { return e.exported.Load() }
func (e *OTLPExporter) DroppedCount() uint64    { return e.dropped.Load() }
func (e *OTLPExporter) SampledOutCount() uint64 { return e.sampledOut.Load() }

// Shutdown flushes queued spans and stops the exporter goroutine cleanly.
func (e *OTLPExporter) Shutdown(ctx context.Context) {
	if e == nil {
		return
	}
	select {
	case <-e.stop:
	default:
		close(e.stop)
	}
	select {
	case <-e.done:
	case <-ctx.Done():
	}
}

func (e *OTLPExporter) loop() {
	defer close(e.done)
	ticker := time.NewTicker(e.flushInterval)
	defer ticker.Stop()
	batch := make([]OTLPSpanRecord, 0, e.batchSize)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		e.sendBatch(batch)
		batch = batch[:0]
	}
	for {
		select {
		case sp := <-e.ch:
			batch = append(batch, sp)
			if len(batch) >= e.batchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-e.stop:
			for {
				select {
				case sp := <-e.ch:
					batch = append(batch, sp)
				default:
					flush()
					return
				}
			}
		}
	}
}

type otlpPayload struct {
	ResourceSpans []otlpResourceSpan `json:"resourceSpans"`
}

type otlpResourceSpan struct {
	Resource   otlpResource    `json:"resource"`
	ScopeSpans []otlpScopeSpan `json:"scopeSpans"`
}

type otlpResource struct {
	Attributes []otlpKV `json:"attributes"`
}

type otlpKV struct {
	Key   string      `json:"key"`
	Value otlpAnyVal  `json:"value"`
}

type otlpAnyVal struct {
	StringValue string `json:"stringValue"`
}

type otlpScopeSpan struct {
	Spans []otlpSpan `json:"spans"`
}

type otlpSpan struct {
	TraceID           string     `json:"traceId"`
	SpanID            string     `json:"spanId"`
	ParentSpanID      string     `json:"parentSpanId,omitempty"`
	Name              string     `json:"name"`
	Kind              int        `json:"kind"`
	StartTimeUnixNano string     `json:"startTimeUnixNano"`
	EndTimeUnixNano   string     `json:"endTimeUnixNano"`
	Status            otlpStatus `json:"status"`
}

type otlpStatus struct {
	Code    int    `json:"code"`
	Message string `json:"message,omitempty"`
}

func (e *OTLPExporter) sendBatch(batch []OTLPSpanRecord) {
	if e.endpoint == "" || len(batch) == 0 {
		return
	}
	bySvc := make(map[string][]otlpSpan)
	for _, r := range batch {
		svc := r.Service
		if svc == "" {
			svc = defaultUnknownService
		}
		st := otlpStatus{Code: otlpStatusOK}
		if r.ErrMsg != "" {
			st = otlpStatus{Code: otlpStatusError, Message: r.ErrMsg}
		}
		bySvc[svc] = append(bySvc[svc], otlpSpan{
			TraceID:           r.TraceID,
			SpanID:            r.SpanID,
			ParentSpanID:      r.ParentSpanID,
			Name:              r.Name,
			Kind:              otlpSpanKindServer,
			StartTimeUnixNano: strconv.FormatInt(r.StartNano, 10),
			EndTimeUnixNano:   strconv.FormatInt(r.EndNano, 10),
			Status:            st,
		})
	}
	payload := otlpPayload{ResourceSpans: make([]otlpResourceSpan, 0, len(bySvc))}
	for svc, spans := range bySvc {
		payload.ResourceSpans = append(payload.ResourceSpans, otlpResourceSpan{
			Resource: otlpResource{Attributes: []otlpKV{
				{Key: otlpAttrServiceName, Value: otlpAnyVal{StringValue: svc}},
				{Key: otlpAttrServiceNamespace, Value: otlpAnyVal{StringValue: e.serviceNamespace}},
			}},
			ScopeSpans: []otlpScopeSpan{{Spans: spans}},
		})
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	req, err := http.NewRequest(http.MethodPost, e.endpoint, bytes.NewReader(raw))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", otlpContentTypeJSON)
	resp, err := e.client.Do(req)
	if err != nil {
		return
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= otlpHTTPStatusMinOK && resp.StatusCode < otlpHTTPStatusMaxOK {
		e.exported.Add(uint64(len(batch)))
		if e.onExported != nil {
			e.onExported(len(batch))
		}
	}
}
