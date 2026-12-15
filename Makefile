# ENGINE optionally selects the docker context the targets run the
# containers on. Unset (the default), the targets use the machine's
# CURRENT docker context; set ENGINE=<context> to pin an engine when
# the current context is not the one you want.
ENGINE ?=
DCTX = $(if $(ENGINE),--context $(ENGINE),)
GOIMG ?= golang:1.27-bookworm@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f
PYIMG ?= python:3.15-bookworm@sha256:685b99956d784f6237ddf974377fde9aca9c8ebbc2a294fcc204c5e5d3b8db6c
NODEIMG ?= node:26-bookworm@sha256:b355f0cc26c413eda7a4e04be3d14a992b5aa37ee2a5d772f626f01f77c47255
COVFLOOR ?= 78
RUNGO = mkdir -p /w && tar -x -C /w && cd /w
# The product version the build target stamps into the binary: the
# git tag without its leading v when one points at HEAD, the
# abbreviated commit otherwise, dev when git is unavailable. The
# release train stamps the tag.
VERSION ?= $(shell (git describe --tags --always --dirty 2>/dev/null || echo dev) | sed 's/^v//')

.PHONY: test vet fmt build matrix doccheck check clients compose-up compose-down odoo-integration

test:
	tar -c --exclude .git --exclude .DS_Store --exclude bin --exclude node_modules . | \
	  docker $(DCTX) run -i --rm $(GOIMG) sh -c '$(RUNGO) && go test ./...'

vet:
	git archive --format=tar HEAD | docker $(DCTX) run -i --rm $(GOIMG) sh -c '$(RUNGO) && go vet ./...'

fmt:
	tar -c --exclude .git --exclude .DS_Store --exclude bin --exclude node_modules . | \
	  docker $(DCTX) run -i --rm $(GOIMG) sh -c '$(RUNGO) && gofmt -w . && tar -c .' | tar -x -C .

build:
	@mkdir -p bin
	git archive --format=tar HEAD | docker $(DCTX) run -i --rm $(GOIMG) sh -c \
	  '$(RUNGO) && CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags "-s -w -X github.com/sulthonzh/forecourt-sim/internal/version.Value=$(VERSION)" -o /out/forecourt-sim ./cmd/forecourt-sim && tar -c -C /out forecourt-sim' \
	  | tar -x -C bin

matrix:
	tar -c --exclude .git --exclude .DS_Store . | \
	  docker $(DCTX) run -i --rm $(GOIMG) sh -c '$(RUNGO) && go run ./tools/genmatrix -out /tmp/matrix.md && cat /tmp/matrix.md' \
	  > docs/faithfulness-matrix.md

doccheck:
	tar -c --exclude .git --exclude .DS_Store . | \
	  docker $(DCTX) run -i --rm $(GOIMG) sh -c '$(RUNGO) && go run ./tools/doccheck'

check:
	git archive --format=tar HEAD | docker $(DCTX) run -i --rm $(GOIMG) sh -c \
	  '$(RUNGO) && test -z "$$(gofmt -l .)" && go vet ./... && \
	   go test ./... -coverprofile=/tmp/cover.out && \
	   go tool cover -func=/tmp/cover.out | tail -1 && \
	   sh tools/check-cover.sh /tmp/cover.out $(COVFLOOR) && \
	   go test -race ./... && \
	   go run ./tools/genmatrix -out /tmp/matrix.md && diff /tmp/matrix.md docs/faithfulness-matrix.md && \
	   go run ./tools/doccheck && \
	   CGO_ENABLED=0 go build -o /tmp/fs ./cmd/forecourt-sim && echo CHECK-OK'

clients:
	tar -c --exclude .git --exclude .DS_Store . | \
	  docker $(DCTX) run -i --rm $(PYIMG) sh -c 'mkdir -p /w && tar -x -C /w && cd /w/clients/python && python -m unittest discover -s tests -t . -v'
	tar -c --exclude .git --exclude .DS_Store . | \
	  docker $(DCTX) run -i --rm $(NODEIMG) sh -c 'mkdir -p /w && tar -x -C /w && cd /w/clients/typescript && npm ci && npm run build && npm test && npm run check:contract'

compose-up:
	docker $(DCTX) compose -p forecourt-sim up -d --build

compose-down:
	docker $(DCTX) compose -p forecourt-sim down -v

# The odoo integration proof runs only when asked for: it starts
# postgres and Odoo Community 20 containers on the engine through
# the docker socket, which the test container needs mounted. One run at a
# time: the test sweeps leftovers labelled forecourt-sim-odoo-itest.
odoo-integration:
	tar -c --exclude .git --exclude .DS_Store --exclude bin --exclude node_modules . | \
	  docker $(DCTX) run -i --rm -v /var/run/docker.sock:/var/run/docker.sock \
	  -e FORECOURT_SIM_ODOO_TEST=1 $(GOIMG) sh -c '$(RUNGO) && \
	  go test -tags integration -run TestOdoo -count=1 -timeout 25m -v ./internal/e2e/'
