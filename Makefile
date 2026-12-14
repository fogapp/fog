BINARY := fogd
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X gitea.lan/matthew/fog/internal/config.Version=fogd-version=$(VERSION)

.PHONY: build frontend backend dev-backend dev-frontend test vet gen-types fmt tidy typecheck deadcode check check-steps clean

build: frontend backend

backend:
	CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags '$(LDFLAGS)' -o bin/$(BINARY) ./cmd/fogd
	CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags '$(LDFLAGS)' -o bin/fog-setup ./cmd/fog-setup
	CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags '$(LDFLAGS)' -o bin/fog-locker ./cmd/fog-locker
	CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags '$(LDFLAGS)' -o bin/fog ./cmd/fog

frontend:
	cd frontend && npm ci
	cd frontend && npm run build

# Cross-compile for the home server
build-linux: frontend
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false -ldflags '$(LDFLAGS)' -o bin/$(BINARY)-linux-amd64 ./cmd/fogd
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -buildvcs=false -ldflags '$(LDFLAGS)' -o bin/$(BINARY)-linux-arm64 ./cmd/fogd
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false -ldflags '$(LDFLAGS)' -o bin/fog-setup-linux-amd64 ./cmd/fog-setup
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false -ldflags '$(LDFLAGS)' -o bin/fog-console-linux-amd64 ./cmd/fog-console
	# The locker reader: runs anywhere, reads a bucket back without a fog.
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false -ldflags '$(LDFLAGS)' -o bin/fog-locker-linux-amd64 ./cmd/fog-locker
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -buildvcs=false -ldflags '$(LDFLAGS)' -o bin/fog-locker-darwin-arm64 ./cmd/fog-locker
	# The command line: drives a fog over /admin/v1 from any machine.
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false -ldflags '$(LDFLAGS)' -o bin/fog-linux-amd64 ./cmd/fog
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -buildvcs=false -ldflags '$(LDFLAGS)' -o bin/fog-linux-arm64 ./cmd/fog
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -buildvcs=false -ldflags '$(LDFLAGS)' -o bin/fog-darwin-arm64 ./cmd/fog
	CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -trimpath -buildvcs=false -ldflags '$(LDFLAGS)' -o bin/fog-darwin-amd64 ./cmd/fog

dev-backend:
	FOG_DATA_DIR=./.devdata FOG_DEV=1 go run ./cmd/fogd

dev-frontend:
	cd frontend && npm run dev

# Installer wizard against the mock agent: `make dev-setup` + `make dev-setup-frontend`.
# FOG_SETUP_REPAIR=1 gives the recovery menu; FOG_SETUP_MOCK_INSTALLED=1 the
# "this machine is already a Fog server" screen (stick left plugged in).
dev-setup:
	FOG_SETUP_MOCK=1 go run ./cmd/fog-setup

dev-setup-frontend:
	cd frontend && npm run dev:setup

# The flashable USB installer: builds the target OS and live environment in
# a Docker container, then assembles imaging/out/fog-installer-x86_64.img.
installer-image: build-linux
	imaging/build.sh all

# Boots the built image in QEMU, installs onto a virtual disk, reboots into
# it, and asserts the dashboard answers signed-in. The release gate for the
# image; slow without KVM.
installer-e2e:
	imaging/test/e2e.sh

test:
	go test -race -timeout 30m ./...

vet:
	go vet ./...

# frontend/src/api.gen.ts and frontend/setup/types.gen.ts are generated from
# the Go structs the APIs encode (outputs in internal/tools/tsgen/roots.go).
# `make test` (internal/tools/tsgen) fails while one is stale.
gen-types:
	go run ./internal/tools/tsgen

# gofmt -l lists what it would change and exits 0 either way, so the gate
# is on its output being empty.
fmt:
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "$$out"; echo "not gofmt'd: run gofmt -w on the files above"; exit 1; fi

# go.mod lists exactly what the code imports: a dependency nothing uses any
# more (a feature moved out, its library left behind) fails here, as an
# unreachable function fails deadcode.
tidy:
	@go mod tidy -diff || { echo "go.mod is not tidy: run go mod tidy"; exit 1; }

# npx tsc needs the toolchain installed; on a fresh clone this target
# bootstraps it so the release gate fails on real type errors, not on a
# missing node_modules.
frontend/node_modules: frontend/package-lock.json
	cd frontend && npm ci

# tsc, then eslint for the hooks rules (call order, dependency lists) tsc
# can't see.
typecheck: frontend/node_modules
	cd frontend && npm run lint

# Unreachable code fails the build: Go functions no binary or test reaches
# (scripts/deadcode.sh), and files, exports and dependencies nothing uses
# in the frontend (knip).
deadcode: frontend/node_modules
	./scripts/deadcode.sh
	cd frontend && npm run knip

# Everything CI runs, in one command. release.sh gates on this, so a release
# cannot be cut from a tree that doesn't pass.
#
# A pass is recorded in bin/.check-passed as the id of exactly what was
# checked (scripts/check-id: the tree the working directory would commit
# as, and the toolchains). release.sh skips its own run for a clean tree
# with that id, so checking before the commit and releasing after costs one
# run, not two. The id is taken before and after: a tree edited while the
# checks ran records nothing.
check:
	@rm -f bin/.check-passed
	@before=$$(scripts/check-id) && \
	$(MAKE) --no-print-directory check-steps && \
	after=$$(scripts/check-id) && \
	if [ "$$before" = "$$after" ]; then \
		mkdir -p bin && echo "$$after" > bin/.check-passed; \
	else \
		echo "the tree changed while the checks ran: they passed, but release.sh will run them again"; \
	fi

check-steps: fmt tidy vet test typecheck deadcode

clean:
	rm -rf bin frontend/dist imaging/out
