# Needs a POSIX shell (Linux, macOS, or Git Bash on Windows).
VERSION ?= 1.0.0
DATE    := $(shell date -u +%Y-%m-%d)
LDFLAGS := -s -w -X main.Version=$(VERSION) -X main.BuildDate=$(DATE)
export CGO_ENABLED = 0
# Not ./...: the gitignored topics/ data dir can hold learners' .go answers.
PKGS := ./cmd/... ./internal/... ./skills/...

.PHONY: test lint vuln release clean

test:
	test -z "$$(gofmt -l cmd internal skills)"
	go vet $(PKGS)
	go test $(PKGS)

lint:
	test -z "$$(gofmt -l cmd internal skills)"
	go vet $(PKGS)
	go run honnef.co/go/tools/cmd/staticcheck@latest $(PKGS)

vuln:
	go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 $(PKGS)

release: test
	@if [ -n "$$(git status --porcelain)" ]; then \
		echo "ERROR: working tree is dirty; commit or stash changes before building release" >&2; \
		exit 1; \
	fi
	rm -rf dist
	mkdir -p dist
	GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/hub.exe ./cmd/hub
	GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/hub ./cmd/hub
	# macOS builds are not tested on a Mac (T22.22).
	GOOS=darwin  GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/hub-macos-arm64 ./cmd/hub
	GOOS=darwin  GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/hub-macos-amd64 ./cmd/hub
	cp INSTALL.md dist/
	@REV=$$(git rev-parse HEAD); \
	for b in dist/hub dist/hub.exe dist/hub-macos-arm64 dist/hub-macos-amd64; do \
		if go version -m $$b | grep -q "vcs.modified=true"; then \
			echo "ERROR: $$b built with dirty VCS state" >&2; exit 1; \
		fi; \
		if ! go version -m $$b | grep -q "vcs.revision=$$REV"; then \
			echo "ERROR: $$b revision does not match HEAD ($$REV)" >&2; exit 1; \
		fi; \
	done
	@diff -u INSTALL.md dist/INSTALL.md

clean:
	rm -rf dist
