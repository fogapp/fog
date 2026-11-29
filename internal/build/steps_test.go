package build

import (
	"testing"
	"time"
)

const stepsLog = `$ docker buildx build --builder fog-build-stream --load -t fog/stream:22d7e2e5c299 .
#1 [internal] load build definition from Dockerfile
#1 DONE 0.0s
#7 [base 1/4] FROM docker.io/library/ruby:3.4.2-slim@sha256:342b
#7 DONE 0.1s
#11 [base 3/4] RUN apt-get update -qq &&     apt-get install -y curl
#11 CACHED
#22 [build 5/8] COPY . .
#22 DONE 0.9s
#28 [stage-3 3/3] RUN groupadd --system --gid 1000 rails &&     chown -R rails:rails /rails/tmp
#28 0.231 something it printed
#28 [stage-3 3/3] RUN groupadd --system --gid 1000 rails &&     chown -R rails:rails /rails/tmp
#28 DONE 63.2s
#29 exporting to oci image format
#29 DONE 14.1s
`

func TestSteps(t *testing.T) {
	got := Steps(stepsLog)
	want := []Step{
		{Name: "[base 3/4] RUN apt-get update -qq && apt-get install -y curl", Cached: true},
		{Name: "[build 5/8] COPY . .", Took: 900 * time.Millisecond},
		{Name: "[stage-3 3/3] RUN groupadd --system --gid 1000 rails && chown -R rails:rails /rails/tmp", Took: 63200 * time.Millisecond},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("step %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if got[2].Instruction() != "RUN groupadd --system --gid 1000 rails && chown -R rails:rails /rails/tmp" {
		t.Errorf("instruction %q", got[2].Instruction())
	}
	if !Ran(got) || Ran(got[:1]) {
		t.Error("Ran is wrong")
	}
}
