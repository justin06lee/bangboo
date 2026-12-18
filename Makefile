# bangboo — computers for agents.
#
#   make            build bangboo, install it, and check it runs from anywhere
#   make build      just produce ./build/bangboo
#   make install    put bangboo on $PATH
#   make update     replace a live install (MCP servers pick it up on their next start)
#
# Next to a hollow checkout (../hollow), it builds against that checkout rather
# than the published module, so the two can change together.

BINARY  := bangboo
BUILD   := build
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

.PHONY: all build install uninstall update workspace test vet fmt cross check clean check-path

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

check-path:
	@case ":$$PATH:" in *":$(BINDIR):"*) ;; *) \
		echo; echo "  $(BINDIR) is not on your PATH; add it:"; echo "      export PATH=\"$(BINDIR):\$$PATH\"";; esac

check: fmt vet cross test

# The desks package is compiled into other people's programs, and they may
# build without cgo for any of these. It has to keep building that way.
cross:
	@for os in darwin linux windows; do \
		CGO_ENABLED=0 GOOS=$$os go vet ./desks/ || exit 1; \
	done; echo "  cross ok (desks, no cgo: darwin linux windows)"

test:
	@go test ./...

vet:
	@go vet ./... && echo "  vet ok"

fmt:
	@gofmt -l . | grep -v '^$$' && { echo "unformatted files above"; exit 1; } || echo "  fmt ok"

clean:
	@rm -rf $(BUILD)
