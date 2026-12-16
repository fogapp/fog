package offsite

import (
	"context"
	"testing"
)

// The sync reads a Backblaze bucket's lifecycle rule back with the key fog
// keeps: the days fog set, then none once someone removes the rule.
func TestReadLifecycle(t *testing.T) {
	t.Parallel()
	h, b2 := setupHarness(t)
	rep, _, err := h.m.SetupB2(context.Background(), setupReq())
	if err != nil {
		t.Fatal(err)
	}
	target, err := h.st.OffsiteTargetByName("backblaze")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := Lifecycle(h.st, "backblaze"); ok {
		t.Fatal("a rule was known before it was read")
	}
	h.m.readLifecycle(context.Background(), target)
	if days, ok := Lifecycle(h.st, "backblaze"); !ok || days != rep.LifecycleDays {
		t.Fatalf("lifecycle = %d, %v; want %d", days, ok, rep.LifecycleDays)
	}

	b2.mu.Lock()
	b2.buckets["fog-house"]["lifecycleRules"] = []any{}
	b2.mu.Unlock()
	h.m.readLifecycle(context.Background(), target)
	if days, ok := Lifecycle(h.st, "backblaze"); !ok || days != 0 {
		t.Fatalf("after removing the rule: %d, %v", days, ok)
	}
}
