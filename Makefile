.PHONY: build build-windows test check run bench clean

LDFLAGS ?= -s -w

build:
	go build -trimpath -ldflags "$(LDFLAGS)" -o dodo ./cmd/dodo

build-windows:
	@ver=$$(awk -F'"' '/^[[:space:]]*version[[:space:]]*=[[:space:]]*"/ {print $$2; exit}' cmd/dodo/main.go); \
	go run ./cmd/winres --version "$$ver" --arch amd64 --out cmd/dodo/rsrc_windows_amd64.syso; \
	trap 'rm -f cmd/dodo/rsrc_windows_amd64.syso' EXIT; \
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o dodo.exe ./cmd/dodo

run:
	go run ./cmd/dodo .

test:
	go test ./...

check:
	go test -race ./...
	go vet ./...

bench:
	go test ./internal/text ./internal/agent/tools -run '^$$' -bench . -benchmem -count=3

clean:
	rm -f dodo dodo.exe cmd/dodo/rsrc_windows_*.syso coverage.out
