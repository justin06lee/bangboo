# bangboo — computers for agents.
#
#   make            build bangboo, install it, and check it runs from anywhere
#   make build      just produce ./build/bangboo
#   make install    put bangboo on $PATH
#   make update     replace a live install (MCP servers pick it up on their next start)
#   make dist       release binaries for this OS's platforms, in ./dist
#
# Next to a hollow checkout (../hollow), it builds against that checkout rather
# than the published module, so the two can change together.

BINARY  := bangboo
BUILD   := build
DIST    := dist
VERSION := $(shell git describe --tags --match 'v*' --dirty --always 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
HOLLOW  ?= ../hollow

# On a Mac the desktop backend is cgo. Without a pin the binary would need the
# newest macOS of the SDK it was built on, so pin it to what the code needs.
ifeq ($(shell go env GOOS),darwin)
export CGO_ENABLED := 1
export MACOSX_DEPLOYMENT_TARGET ?= 13.0
endif

PREFIX ?= $(shell if [ -w /usr/local/bin ]; then echo /usr/local; else echo $(HOME)/.local; fi)
BINDIR := $(PREFIX)/bin

.PHONY: all build install uninstall update workspace test vet fmt check clean check-path \
        dist dist-darwin dist-linux checksums

all: build install check-path
	@echo
	@echo "  bangboo $(VERSION) installed to $(BINDIR)/$(BINARY)"
	@echo
	@echo "  add a host:        bangboo host add <code from hollow connect>"
	@echo "  give it to Claude: claude mcp add -s user bangboo -- $(BINDIR)/$(BINARY) mcp"
	@echo "  or all of it:      phaethon install"
	@echo

# A go.work pointing at the hollow beside this one, when there is one. It is
# not committed: a clone on its own builds against the published hollow.
workspace:
	@if [ -f $(HOLLOW)/go.mod ] && [ ! -f go.work ]; then go work init . $(HOLLOW) && echo "  workspace: using $(HOLLOW)"; fi

build: workspace
	@mkdir -p $(BUILD)
	go build -trimpath -ldflags '$(LDFLAGS)' -o $(BUILD)/$(BINARY) .

install: build
	@mkdir -p $(BINDIR)
	install -m 0755 $(BUILD)/$(BINARY) $(BINDIR)/$(BINARY)

uninstall:
	@rm -f $(BINDIR)/$(BINARY)

# There is no daemon to stop: a harness starts `bangboo mcp` itself, so the
# new binary is live from the next session a harness opens.
update: uninstall build install check-path
	@echo "  bangboo $(VERSION) is live for new agent sessions"

# Release binaries, each named for the platform it runs on:
# dist/bangboo-<os>-<arch>. Each OS builds its own pair. On a Mac the desktop
# backend is cgo against Apple's frameworks, so the Mac binaries need a Mac;
# clang builds either architecture there, and is told which along with Go so
# the C half matches. On Linux it is all Go, so those two build anywhere.
# They are built against the hollow go.mod names, never a go.work, so what
# ships is what a clone of this repository builds.
ifeq ($(shell go env GOOS),darwin)
dist: dist-darwin
else
dist: dist-linux
endif

dist-darwin:
	@mkdir -p $(DIST)
	GOWORK=off CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 CC='clang -arch arm64' \
		go build -trimpath -ldflags '$(LDFLAGS)' -o $(DIST)/$(BINARY)-darwin-arm64 .
	GOWORK=off CGO_ENABLED=1 GOOS=darwin GOARCH=amd64 CC='clang -arch x86_64' \
		go build -trimpath -ldflags '$(LDFLAGS)' -o $(DIST)/$(BINARY)-darwin-amd64 .

dist-linux:
	@mkdir -p $(DIST)
	GOWORK=off CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
		go build -trimpath -ldflags '$(LDFLAGS)' -o $(DIST)/$(BINARY)-linux-amd64 .
	GOWORK=off CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
		go build -trimpath -ldflags '$(LDFLAGS)' -o $(DIST)/$(BINARY)-linux-arm64 .

# What a release publishes beside the binaries, in the format both
# `sha256sum -c` and `shasum -a 256 -c` check. A release gathers the binaries
# from a Mac and a Linux machine into one dist/ first, so this does not build.
checksums:
	@cd $(DIST) && if command -v sha256sum >/dev/null 2>&1; then sha256sum $(BINARY)-*; \
		else shasum -a 256 $(BINARY)-*; fi > SHA256SUMS
	@cat $(DIST)/SHA256SUMS

check-path:
	@case ":$$PATH:" in *":$(BINDIR):"*) ;; *) \
		echo; echo "  $(BINDIR) is not on your PATH; add it:"; echo "      export PATH=\"$(BINDIR):\$$PATH\"";; esac

check: fmt vet test

test:
	@go test ./...

vet:
	@go vet ./... && echo "  vet ok"

fmt:
	@gofmt -l . | grep -v '^$$' && { echo "unformatted files above"; exit 1; } || echo "  fmt ok"

clean:
	@rm -rf $(BUILD) $(DIST)
