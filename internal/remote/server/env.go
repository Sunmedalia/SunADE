package server

import (
	"os"
	"path/filepath"
	"strings"

	"sunade/internal/toolpath"
	"sunade/internal/workspace"
)

// remoteToolsDir returns ~/.sunade-server/tools so remote managed tools live
// alongside ~/.sunade-server/bin and ~/.sunade-server/run.
func remoteToolsDir() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return filepath.Join(os.TempDir(), "sunade-server-tools")
	}
	return filepath.Join(home, ".sunade-server", "tools")
}

// configureServerTools wires the headless remote server's LocalBackend with
// SunADE's unified 6-tier tool resolver and ~/.sunade-server/tools managed
// tools root. Unless skipEnvProbe is set (in tests), it kicks off a non-blocking
// Tier 6 background probe so login shell and toolchain dirs are warmed quickly.
func configureServerTools(local *workspace.LocalBackend, skipEnvProbe bool) {
	if local == nil {
		return
	}
	toolsDir := remoteToolsDir()
	cfg := toolpath.ResolverConfig{
		ManagedBinDir:      filepath.Join(toolsDir, "bin"),
		ShellProbeMode:     toolpath.ShellProbeLogin,
		DetectMason:        true,
		DisableSystemProbe: skipEnvProbe,
	}
	local.ConfigureTools(cfg, toolsDir)
	if !skipEnvProbe {
		local.ToolResolver().StartBackgroundProbe()
	}
}

func defaultShell() string {
	if sh := strings.TrimSpace(os.Getenv("SHELL")); sh != "" {
		if _, err := os.Stat(sh); err == nil {
			return sh
		}
	}
	for _, candidate := range []string{"/bin/zsh", "/bin/bash", "/bin/sh"} {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return "/bin/sh"
}
