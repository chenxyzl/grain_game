package traceid

import (
	"context"
	"testing"
	"time"
)

func TestTraceIDPropagationAndSpanHook(t *testing.T) {
	id := New()
	if len(id) != 32 {
		t.Fatalf("expected 32-hex W3C traceId, got %q (len=%d)", id, len(id))
	}
	ctx := WithContext(context.Background(), id)
	if got := FromContext(ctx); got != id {
		t.Fatalf("expected FromContext=%q, got %q", id, got)
	}
	ctx2, id2 := Ensure(ctx)
	if id2 != id || FromContext(ctx2) != id {
		t.Fatalf("Ensure should preserve existing traceId: got %q", id2)
	}
	ctx3, id3 := Ensure(context.Background())
	if len(id3) != 32 || FromContext(ctx3) != id3 {
		t.Fatalf("Ensure should generate fresh traceId: got %q", id3)
	}

	var gotSvc, gotOp, gotTID string
	SetSpanHook(func(service, op, traceID string, _ time.Duration, _ error) {
		gotSvc, gotOp, gotTID = service, op, traceID
	})
	t.Cleanup(func() { SetSpanHook(nil) })
	RecordSpan(nil, "gate", "10601", id, 5*time.Millisecond, nil)
	if gotSvc != "gate" || gotOp != "10601" || gotTID != id {
		t.Fatalf("unexpected span hook call: %q %q %q", gotSvc, gotOp, gotTID)
	}
}
