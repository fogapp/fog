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
		{Name: "[base 3/4] RUN apt-get update -qq && apt-get install -y curl", Cached: true, OnImage: true},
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

// A step found in the cache and then run after all ran.
func TestStepsCachedThenRun(t *testing.T) {
	got := Steps("#16 [base 3/3] RUN apt-get update\n#16 CACHED\n#11 DONE 4.1s\n#16 [base 3/3] RUN apt-get update\n#16 DONE 119.6s\n")
	if len(got) != 1 || got[0].Cached || got[0].Took != 119600*time.Millisecond {
		t.Errorf("got %+v", got)
	}
}

// Only a step nothing was copied in before, in a stage that starts from a
// base image, says the cache was lost by running again.
func TestBeforeCode(t *testing.T) {
	got := BeforeCode(Steps(`#1 [base 1/5] FROM docker.io/library/ruby:3.4
#2 [base 3/5] RUN apt-get update
#3 [base 4/5] COPY --from=node:24-slim /usr/local/bin/node /usr/local/bin/node
#4 [base 5/5] RUN node --version
#5 [build 1/8] RUN apt-get install git
#6 [build 2/8] COPY Gemfile ./
#7 [final 2/3] RUN a step after a WORKDIR, in a stage from another
#8 [console_build 1/6] FROM docker.io/library/node:24-slim
#9 [console_build 3/6] COPY package.json ./
#10 [console_build 4/6] RUN npm ci
#11 [stage-1 1/3] FROM docker.io/library/debian:bookworm-slim
#12 [stage-1 2/3] RUN apt-get install curl
`))
	if len(got) != 2 || !got["[base 3/5] RUN apt-get update"] || !got["[stage-1 2/3] RUN apt-get install curl"] {
		t.Errorf("got %v", got)
	}
}
