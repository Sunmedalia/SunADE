package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Merge only the requested fields, preserving unknown keys, permissions and
// config symlinks. Atomic replacement also protects the first settings save.
func saveSettings(path string, changes map[string]any) error {
	return saveSettingsMode(path, changes, false)
}

func saveSettingsMode(path string, changes map[string]any, private bool) error {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	settings := map[string]json.RawMessage{}
	mode := os.FileMode(0600)
	data, err := os.ReadFile(path)
	if err == nil {
		if err = json.Unmarshal(data, &settings); err != nil {
			return fmt.Errorf("read config: %w", err)
		}
		if info, err := os.Stat(path); err == nil {
			mode = info.Mode().Perm()
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if private {
		mode = 0600
	}
	if settings == nil {
		settings = map[string]json.RawMessage{}
	}
	for key, value := range changes {
		encoded, err := json.Marshal(value)
		if err != nil {
			return err
		}
		for existing := range settings {
			if existing != key && strings.EqualFold(existing, key) {
				delete(settings, existing)
			}
		}
		settings[key] = encoded
	}
	data, err = json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".dodo-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err = f.Chmod(mode); err != nil {
		return err
	}
	if _, err = f.Write(append(data, '\n')); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func SaveActivityIcons(path, mode string) error {
	if !ValidActivityIconMode(mode) {
		return fmt.Errorf("activityIcons must be auto, nerd, unicode, or ascii")
	}
	return saveSettings(path, map[string]any{"activityIcons": mode})
}

func SaveTerminalScrollback(path string, lines int) error {
	if lines < 500 || lines > 100000 {
		return fmt.Errorf("terminalScrollback must be between 500 and 100000")
	}
	return saveSettings(path, map[string]any{"terminalScrollback": lines})
}

func SaveMouseCapture(path string, enabled bool) error {
	return saveSettings(path, map[string]any{"mouseCapture": enabled})
}

func SaveTrustedFolders(path string, folders []string) error {
	if folders == nil {
		folders = []string{}
	}
	return saveSettings(path, map[string]any{"trustedFolders": folders})
}

func SaveDefaultAgent(path, agentID string) error {
	return saveSettings(path, map[string]any{"defaultAgent": strings.TrimSpace(agentID)})
}

func SaveAgents(path string, agents map[string]AgentConfig) error {
	if agents == nil {
		agents = map[string]AgentConfig{}
	}
	return saveSettings(path, map[string]any{"agents": agents})
}

func SaveAgentReview(path string, review AgentReviewConfig) error {
	return saveSettings(path, map[string]any{"agentReview": review})
}
