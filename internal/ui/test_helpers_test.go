package ui

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sourcegraph/jsonrpc2"
	"sunade/internal/config"
	"sunade/internal/lsp"
	"sunade/internal/workspace"
)

type mockLSPBackend struct {
	*workspace.LocalBackend
	remote bool

	mu       sync.Mutex
	started  []config.Server
	conns    []*jsonrpc2.Conn
	resolved int
}

func (m *mockLSPBackend) Target() workspace.Target {
	t := m.LocalBackend.Target()
	if m.remote {
		t.IsRemote = true
		t.Host = "devbox"
	}
	return t
}

func (m *mockLSPBackend) StartLSPWithOptions(ctx context.Context, root string, server config.Server, _ workspace.ToolExecOptions, onDiagnostics func(lsp.Diagnostics), onMessage func(string)) (*lsp.Client, error) {
	return m.StartLSP(ctx, root, server, onDiagnostics, onMessage)
}

func (m *mockLSPBackend) StartLSP(ctx context.Context, root string, server config.Server, onDiagnostics func(lsp.Diagnostics), onMessage func(string)) (*lsp.Client, error) {
	m.mu.Lock()
	m.started = append(m.started, server)
	m.mu.Unlock()

	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	srvConn := jsonrpc2.NewConn(ctx, jsonrpc2.NewBufferedStream(testStdio{c2sR, c2sW}, jsonrpc2.VSCodeObjectCodec{}), jsonrpc2.HandlerWithError(func(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request) (any, error) {
		switch req.Method {
		case "initialize":
			return map[string]any{
				"capabilities": map[string]any{
					"positionEncoding": "utf-16",
					"textDocumentSync": 2,
					"completionProvider": map[string]any{
						"resolveProvider":   true,
						"triggerCharacters": []string{".", ":"},
					},
				},
			}, nil
		case "textDocument/completion":
			return map[string]any{
				"isIncomplete": false,
				"items": []map[string]any{
					{
						"label":            "println!",
						"kind":             3,
						"insertText":       "println!($1)$0",
						"insertTextFormat": 2,
					},
					{
						"label": "HashMap",
						"kind":  7,
						"data":  map[string]any{"import": "std::collections::HashMap"},
					},
				},
			}, nil
		case "completionItem/resolve":
			m.mu.Lock()
			m.resolved++
			m.mu.Unlock()
			var item map[string]any
			if req.Params != nil {
				_ = json.Unmarshal(*req.Params, &item)
			}
			if label, _ := item["label"].(string); label != "HashMap" {
				return item, nil
			}
			return map[string]any{
				"label":  "HashMap",
				"detail": "use std::collections::HashMap",
				"additionalTextEdits": []map[string]any{{
					"range":   map[string]any{"start": map[string]int{"line": 0, "character": 0}, "end": map[string]int{"line": 0, "character": 0}},
					"newText": "use std::collections::HashMap;\n",
				}},
			}, nil
		case "shutdown":
			return nil, nil
		default:
			return nil, nil
		}
	}))
	m.mu.Lock()
	m.conns = append(m.conns, srvConn)
	m.mu.Unlock()
	closeExtra := func() {
		_ = srvConn.Close()
		_ = c2sR.Close()
		_ = c2sW.Close()
		_ = s2cR.Close()
		_ = s2cW.Close()
	}
	return lsp.StartStream(ctx, root, server, testStdio{s2cR, c2sW}, nil, closeExtra, onDiagnostics, onMessage)
}

func (m *mockLSPBackend) startCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.started)
}

func (m *mockLSPBackend) lastStarted() config.Server {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.started[len(m.started)-1]
}

func (m *mockLSPBackend) resolveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.resolved
}

func waitUIUntil(t *testing.T, a *App, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for {
			select {
			case fn := <-a.updates:
				fn()
			default:
				goto checked
			}
		}
	checked:
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for UI condition")
}

func statusBarRowText(a *App) string {
	w, h := a.screen.Size()
	if h <= 0 || w <= 0 {
		return ""
	}
	var b strings.Builder
	for x := 0; x < w; x++ {
		str, _, _ := a.screen.Get(x, h-1)
		if str == "" {
			b.WriteByte(' ')
		} else {
			b.WriteString(str)
		}
	}
	return b.String()
}

type uiStoreRoundTrip func(*http.Request) (*http.Response, error)

func (f uiStoreRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func fullScreenDump(a *App) string {
	_, h := a.screen.Size()
	var b strings.Builder
	for y := 0; y < h; y++ {
		b.WriteString(screenRowText(a, y))
		b.WriteByte('\n')
	}
	return b.String()
}

func assertButtonsValid(t *testing.T, a *App, label string) {
	t.Helper()
	w, h := a.screen.Size()
	for i, b := range a.buttons {
		if b.X < 0 || b.Y < 0 || b.X+b.W > w || b.Y >= h {
			t.Fatalf("%s: button out of bounds (%dx%d): %+v", label, w, h, b)
		}
		for _, other := range a.buttons[:i] {
			if b.Y == other.Y && b.X < other.X+other.W && b.X+b.W > other.X {
				t.Fatalf("%s: overlapping buttons (%dx%d): %+v vs %+v", label, w, h, b, other)
			}
		}
	}
}
