STATICCHECK := honnef.co/go/tools/cmd/staticcheck@v0.8.2
GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.9.0
GO_BUDGET := 1500
PREFIX ?= $(HOME)/.local
VERSION ?= $(shell git describe --always --dirty)

.PHONY: test quality bench budget fixtures build install uninstall install-test

test:
	go test ./...

quality:
	@unformatted="$$(find . -path ./.git -prune -o -path ./archive -prune -o -name '*.go' -print0 | xargs -0 -r gofmt -l)"; \
	status=$$?; \
	if [ "$$status" -ne 0 ]; then \
		echo "quality: gofmt failed with status $$status"; \
		exit 1; \
	fi; \
	if [ -n "$$unformatted" ]; then \
		echo "$$unformatted"; \
		echo "quality: gofmt: the files above are not formatted"; \
		exit 1; \
	fi
	go vet ./...
	go vet testdata/gen.go
	go run $(STATICCHECK) ./...
	go run $(GOVULNCHECK) ./...
	SKALD_REQUIRE_MODELS=1 go test ./...
	scripts/budget.sh go $(GO_BUDGET)

bench:
	SKALD_BENCH=1 go test ./internal/sherpa -run Latency -bench . -count 1

budget:
	scripts/budget.sh go $(GO_BUDGET)

fixtures:
	@echo "fixtures: rewrites testdata/*.wav with new audio; update gates.md 12.1"
	go run testdata/gen.go

build:
	go build -ldflags "-s -w -X main.version=$(VERSION)" -o skald ./cmd/skald

install: build
	sh scripts/install.sh "$(PREFIX)"

uninstall:
	rm -f "$(PREFIX)/bin/skald" "$(PREFIX)/share/applications/skald.desktop"
	rm -f "$(PREFIX)/lib/skald/libonnxruntime.so" "$(PREFIX)/lib/skald/libsherpa-onnx-c-api.so" "$(PREFIX)/lib/skald/libsherpa-onnx-cxx-api.so"

install-test:
	python3 scripts/install_test.py
