package apps

import (
	"context"
	"testing"
)

// The same stage groups as one name in glass, whatever commit or app it
// named this time.
func TestStageSpanName(t *testing.T) {
	for in, want := range map[string]string{
		"building image (commit 8f3712676e90)":       "building image",
		"waiting for hub to finish switching over":   "waiting for another app's switchover",
		"deploying 8f3712676e90":                     "deploying",
		"taking a snapshot: dumping the database":    "taking a snapshot",
		"running release command":                    "running release command",
		"skipping the pre-update snapshot, as asked": "skipping the pre-update snapshot, as asked",
	} {
		if got := stageSpanName(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// Tracing stages outside a glass transaction costs nothing and breaks
// nothing: the stages and the log go on as before.
func TestTraceStagesWithoutTransaction(t *testing.T) {
	l := &liveDeploy{}
	end := l.traceStages(context.Background())
	l.setStage("fetching source")
	l.setStage("building image (commit abc)")
	end()
	l.setStage("after")
	if l.stage != "after" || l.traceCtx != nil {
		t.Fatalf("stage %q, still tracing: %v", l.stage, l.traceCtx != nil)
	}
}
