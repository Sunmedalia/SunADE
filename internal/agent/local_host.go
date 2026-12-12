package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"dodo/internal/acp"
	"dodo/internal/config"
	"dodo/internal/review"
	"dodo/internal/workspace"
)

// LocalHostEnv is a standalone HostEnv backed directly by workspace.LocalBackend,
// used by headless CLI runs, ACP server mode, and automated eval harnesses.
type LocalHostEnv struct {
	Root         string
	ReadOnlyMode bool
	AutoApprove  bool
	// SecretEnv names extra environment variables (e.g. configured provider
	// apiKeyEnv values) stripped from agent-run commands.
	SecretEnv []string
	// ExtraEnv holds key=value pairs appended/overridden on agent-run commands
	// (e.g. DODO_DAEMON_SOCK / DODO_PANE_ID for mux self-orchestration).
	ExtraEnv     []string
	backend      workspace.Backend
	PermissionFn func(ctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error)
}

func NewLocalHostEnv(root string, readOnly, autoApprove bool) *LocalHostEnv {
	abs, err := filepath.Abs(root)
	if err == nil {
		root = abs
	}
	return &LocalHostEnv{
		Root:         filepath.Clean(root),
		ReadOnlyMode: readOnly,
		AutoApprove:  autoApprove,
		backend:      workspace.NewLocalBackend(),
	}
}

func (h *LocalHostEnv) WorkspaceRoot() string      { return h.Root }
func (h *LocalHostEnv) IsRemote() bool             { return false }
func (h *LocalHostEnv) TargetOS() string           { return runtime.GOOS }
func (h *LocalHostEnv) ReadOnly() bool             { return h.ReadOnlyMode }
func (h *LocalHostEnv) Backend() workspace.Backend { return h.backend }

func (h *LocalHostEnv) PathGuard() acp.PathGuard {
	return acp.PathGuard{
		Root:     h.Root,
		IsRemote: false,
		EvalSymlinks: func(_ context.Context, p string) (string, error) {
			return filepath.EvalSymlinks(p)
		},
	}
}

func (h *LocalHostEnv) WriteWorkspaceText(ctx context.Context, absPath, content, _ string, cond WriteCondition) (WriteOutcome, error) {
	if h.ReadOnlyMode {
		return WriteOutcome{}, errors.New("workspace is read-only")
	}
	if err := acp.ValidateTextPayload(content, acp.MaxWriteFileBytes); err != nil {
		return WriteOutcome{}, err
	}
	resolved, err := h.PathGuard().ResolveWrite(ctx, h.Root, absPath)
	if err != nil {
		return WriteOutcome{}, err
	}
	if parent := filepath.Dir(resolved); parent != "" && parent != "." {
		if err := os.MkdirAll(parent, 0755); err != nil {
			return WriteOutcome{}, err
		}
	}
	var oldText string
	var oldExists, oldBOM, oldCRLF bool
	var diskState workspace.DiskState
	_, data, exists, st, err := h.backend.FileStore().OpenData(resolved)
	if err != nil {
		return WriteOutcome{}, err
	}
	if cond.RequireOldState {
		if exists != cond.ExpectedOldExist || (exists && cond.HasExpectedHash && st.Hash != cond.ExpectedOldHash) {
			return WriteOutcome{}, fmt.Errorf("%w: %s", ErrWriteConflict, absPath)
		}
	}
	if exists {
		oldExists = true
		diskState = st
		if bytes.IndexByte(data, 0) < 0 && utf8.Valid(data) {
			oldText, oldBOM, oldCRLF = workspace.DecodeText(data)
		}
	}
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	saved, err := h.backend.FileStore().SaveData(resolved, EncodeTextLike(normalized, oldBOM, oldCRLF), diskState.Hash, oldExists, false)
	if err != nil {
		if errors.Is(err, workspace.ErrConflict) {
			return WriteOutcome{}, fmt.Errorf("%w: %s", ErrWriteConflict, absPath)
		}
		return WriteOutcome{}, err
	}
	if inv, ok := h.backend.(workspace.SearchCacheInvalidator); ok {
		inv.InvalidateSearchCache([]string{resolved}, !oldExists)
	}
	added, removed := review.CountChanges(oldText, normalized)
	return WriteOutcome{
		AbsPath:   resolved,
		OldText:   oldText,
		OldExists: oldExists,
		NewText:   normalized,
		NewHash:   saved.Hash,
		Added:     added,
		Removed:   removed,
	}, nil
}

func (h *LocalHostEnv) RequestPermission(ctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
	if h.PermissionFn != nil {
		return h.PermissionFn(ctx, req)
	}
	if h.AutoApprove {
		for _, opt := range req.Options {
			if opt.Kind == acp.PermissionAllowOnce || opt.Kind == acp.PermissionAllowAlways {
				return acp.SelectedPermissionResult(opt.OptionID), nil
			}
		}
	}
	for _, opt := range req.Options {
		if opt.Kind == acp.PermissionRejectOnce || opt.Kind == acp.PermissionRejectAlways {
			return acp.SelectedPermissionResult(opt.OptionID), nil
		}
	}
	return acp.CancelledPermissionResult(), nil
}

func (h *LocalHostEnv) RunHostCommand(ctx context.Context, req CommandRequest, onOutput func([]byte)) (CommandResult, error) {
	if strings.TrimSpace(req.Command) == "" {
		return CommandResult{}, errors.New("command is required")
	}
	if h.ReadOnlyMode {
		return CommandResult{}, errors.New("workspace is read-only")
	}
	cwd, err := h.PathGuard().ResolveDir(ctx, req.CWD)
	if err != nil {
		return CommandResult{}, err
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	env := SanitizedCommandEnv(h.SecretEnv...)
	if len(h.ExtraEnv) > 0 {
		env = mergeEnvPairs(env, h.ExtraEnv)
	}
	return runPlatformCommand(runCtx, h.Root, cwd, req, env, onOutput)
}

func envKeyNorm(k string) string {
	if runtime.GOOS == "windows" {
		return strings.ToUpper(k)
	}
	return k
}

func mergeEnvPairs(base, extra []string) []string {
	if len(extra) == 0 {
		return base
	}
	override := make(map[string]string, len(extra))
	order := make([]string, 0, len(extra))
	for _, kv := range extra {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || strings.TrimSpace(k) == "" {
			continue
		}
		nk := envKeyNorm(k)
		if _, exists := override[nk]; !exists {
			order = append(order, nk)
		}
		override[nk] = kv
	}
	out := make([]string, 0, len(base)+len(order))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if ok {
			if _, replaced := override[envKeyNorm(k)]; replaced {
				continue
			}
		}
		out = append(out, kv)
	}
	for _, nk := range order {
		out = append(out, override[nk])
	}
	return out
}

func (h *LocalHostEnv) RemoteProxyURL(_ context.Context) (string, error) {
	return "", nil
}

type callbackWriter struct {
	write func([]byte)
}

func (w *callbackWriter) Write(p []byte) (int, error) {
	w.write(p)
	return len(p), nil
}

var _ io.Writer = (*callbackWriter)(nil)

// providerSecretEnv lists LLM provider credential variables that agent-run
// commands never need; stripping them keeps a prompt-injected `env` or curl
// from exfiltrating the keys the native agent itself authenticates with.
var providerSecretEnv = map[string]bool{
	"ANTHROPIC_API_KEY":    true,
	"ANTHROPIC_AUTH_TOKEN": true,
	"OPENAI_API_KEY":       true,
	"GEMINI_API_KEY":       true,
	"GOOGLE_API_KEY":       true,
	"DEEPSEEK_API_KEY":     true,
	"OPENROUTER_API_KEY":   true,
	"DASHSCOPE_API_KEY":    true,
	"MOONSHOT_API_KEY":     true,
	"XAI_API_KEY":          true,
	"GROQ_API_KEY":         true,
	"MISTRAL_API_KEY":      true,
	"AZURE_OPENAI_API_KEY": true,
}

// SanitizedCommandEnv filters Dodo-internal secrets and LLM provider API keys
// (plus any names passed in extra, e.g. configured apiKeyEnv values) while
// preserving developer toolchains (PATH, GOPATH, HOME, etc.).
func SanitizedCommandEnv(extra ...string) []string {
	drop := make(map[string]bool, len(extra))
	for _, e := range extra {
		if e = strings.TrimSpace(e); e != "" {
			drop[strings.ToUpper(e)] = true
		}
	}
	var out []string
	for _, kv := range os.Environ() {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(k)
		if strings.HasPrefix(upper, "DODO_AGENT_SECRET") || providerSecretEnv[upper] || drop[upper] {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// EncodeTextLike re-applies the original file's BOM and CRLF line endings to
// LF-normalized agent output so edits don't rewrite every line of a Windows file.
func EncodeTextLike(normalized string, bom, crlf bool) []byte {
	text := normalized
	if crlf {
		text = strings.ReplaceAll(text, "\n", "\r\n")
	}
	if bom {
		return append([]byte{0xef, 0xbb, 0xbf}, text...)
	}
	return []byte(text)
}

// ProviderSecretEnvNames returns the apiKeyEnv variable names of all configured
// providers, for LocalHostEnv.SecretEnv.
func ProviderSecretEnvNames(na config.NativeAgentConfig) []string {
	var out []string
	for _, p := range na.Providers {
		if n := strings.TrimSpace(p.APIKeyEnv); n != "" {
			out = append(out, n)
		}
	}
	return out
}
