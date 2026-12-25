package errcode

import (
	"errors"
	"fmt"
	"slices"
	"testing"
)

func TestBizErrorIsAndParams(t *testing.T) {
	base := ErrConditionNotMet
	withP := base.WithParams("has_currency", "gold", "100")
	wrapped := fmt.Errorf("gate check failed: %w", withP)

	if !errors.Is(wrapped, ErrConditionNotMet) {
		t.Fatal("expected errors.Is to match wrapped parameterized BizError")
	}
	if errors.Is(wrapped, ErrAssetInsufficient) {
		t.Fatal("unrelated BizError should not match")
	}
	if code, ok := CodeOf(wrapped); !ok || code != CodeConditionNotMet {
		t.Fatalf("expected code=%d, got %d ok=%v", CodeConditionNotMet, code, ok)
	}
	be, ok := As(wrapped)
	if !ok || !slices.Equal(be.Params, []string{"has_currency", "gold", "100"}) {
		t.Fatalf("unexpected extracted BizError: %+v", be)
	}
	if len(base.Params) != 0 {
		t.Fatal("WithParams must not mutate canonical singleton BizError")
	}
}
