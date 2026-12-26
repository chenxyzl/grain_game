package traceid

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestW3CTraceparentFormatAndParse(t *testing.T) {
	tc := TraceContext{
		TraceID: New(),
		SpanID:  NewSpanID(),
		Sampled: true,
	}
	hdr := FormatTraceparent(tc)
	parsed, ok := ParseTraceparent(hdr)
	if !ok || parsed.TraceID != tc.TraceID || parsed.SpanID != tc.SpanID || !parsed.Sampled {
		t.Fatalf("traceparent round-trip mismatch: hdr=%q parsed=%+v ok=%v", hdr, parsed, ok)
	}
	if _, ok := ParseTraceparent("invalid-header"); ok {
		t.Fatalf("expected invalid traceparent to fail parsing")
	}
}

func TestOTLPExporterAsyncBatchingAndSpanHook(t *testing.T) {
	var (
		mu       sync.Mutex
		received []otlpPayload
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var p otlpPayload
		if err := json.Unmarshal(body, &p); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		received = append(received, p)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	exp := NewOTLPExporter(OTLPExporterOptions{
		Endpoint:         srv.URL + "/v1/traces",
		ServiceNamespace: "grain_game_test",
		BatchSize:        2,
		FlushInterval:    50 * time.Millisecond,
	})
	SetSpanHook(exp.Hook())
	defer SetSpanHook(nil)

	tid := New()
	RecordSpan(nil, "gate", "10400", tid, 12*time.Millisecond, nil)
	RecordSpan(nil, "world", "scene_move", tid, 5*time.Millisecond, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	exp.Shutdown(ctx)

	if exp.ExportedCount() != 2 || exp.DroppedCount() != 0 {
		t.Fatalf("expected 2 exported spans and 0 dropped, got exported=%d dropped=%d", exp.ExportedCount(), exp.DroppedCount())
	}
	mu.Lock()
	defer mu.Unlock()
	totalSpans := 0
	for _, p := range received {
		for _, rs := range p.ResourceSpans {
			for _, ss := range rs.ScopeSpans {
				for _, sp := range ss.Spans {
					if sp.TraceID != tid {
						t.Fatalf("expected shared traceId %q, got %q", tid, sp.TraceID)
					}
					totalSpans++
				}
			}
		}
	}
	if totalSpans != 2 {
		t.Fatalf("expected 2 spans received by OTLP collector, got %d", totalSpans)
	}
}
