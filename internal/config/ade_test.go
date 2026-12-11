package config

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestADEDefaultsAndEffectiveHelpers(t *testing.T) {
	def := Default()
	if def.ADE.EffectiveDefaultStage() != ADEStageReview ||
		def.ADE.EffectiveAutoSwitchReview() != ADEAutoSwitchReviewBadge ||
		def.ADE.EffectiveAgentRatio() != DefaultADEAgentRatio ||
		def.ADE.EffectiveDefaultMuxLayout() != ADEMuxLayoutFocused ||
		def.ADE.EffectiveMaxActiveLanes() != DefaultADEMaxActiveLanes ||
		!def.ADE.EffectiveShowSessionsSidebar() ||
		def.ADE.EffectiveWorktreeBaseDir() != DefaultADEWorktreeBaseDir {
		t.Fatalf("unexpected default ADE config: %+v", def.ADE)
	}

	// Zero-value ADEConfig must yield all defaults.
	var zeroADE ADEConfig
	if zeroADE.EffectiveDefaultStage() != ADEStageReview ||
		zeroADE.EffectiveAutoSwitchReview() != ADEAutoSwitchReviewBadge ||
		zeroADE.EffectiveAgentRatio() != DefaultADEAgentRatio ||
		zeroADE.EffectiveDefaultMuxLayout() != ADEMuxLayoutFocused ||
		zeroADE.EffectiveMaxActiveLanes() != DefaultADEMaxActiveLanes ||
		!zeroADE.EffectiveShowSessionsSidebar() ||
		zeroADE.EffectiveWorktreeBaseDir() != DefaultADEWorktreeBaseDir {
		t.Fatalf("zero ADEConfig did not fall back to defaults: %+v", zeroADE)
	}

	// Validators.
	for _, valid := range []string{"review", "code", "terminal", " Review "} {
		if !ValidADEStage(valid) {
			t.Fatalf("ValidADEStage(%q) = false, want true", valid)
		}
	}
	// Legacy "overview" normalizes silently to "review".
	if got := (ADEConfig{DefaultStage: "overview"}).EffectiveDefaultStage(); got != ADEStageReview {
		t.Fatalf("legacy overview stage normalized to %q, want %q", got, ADEStageReview)
	}
	for _, invalid := range []string{"", "editor", "diff"} {
		if ValidADEStage(invalid) {
			t.Fatalf("ValidADEStage(%q) = true, want false", invalid)
		}
	}
	for _, valid := range []string{"badge", "auto", "off", " AUTO "} {
		if !ValidADEAutoSwitchReview(valid) {
			t.Fatalf("ValidADEAutoSwitchReview(%q) = false, want true", valid)
		}
	}
	for _, invalid := range []string{"", "always", "on"} {
		if ValidADEAutoSwitchReview(invalid) {
			t.Fatalf("ValidADEAutoSwitchReview(%q) = true, want false", invalid)
		}
	}
	for _, valid := range []string{"focused", "split-h", "split-v", "grid", " Split-H "} {
		if !ValidADEMuxLayout(valid) {
			t.Fatalf("ValidADEMuxLayout(%q) = false, want true", valid)
		}
	}
	for _, invalid := range []string{"", "horizontal", "tabs"} {
		if ValidADEMuxLayout(invalid) {
			t.Fatalf("ValidADEMuxLayout(%q) = true, want false", invalid)
		}
	}

	// Normalization & clamping.
	if got := (ADEConfig{DefaultStage: " Terminal "}).EffectiveDefaultStage(); got != ADEStageTerminal {
		t.Fatalf("EffectiveDefaultStage = %q, want terminal", got)
	}
	if got := (ADEConfig{AutoSwitchReview: " OFF "}).EffectiveAutoSwitchReview(); got != ADEAutoSwitchReviewOff {
		t.Fatalf("EffectiveAutoSwitchReview = %q, want off", got)
	}
	if got := (ADEConfig{DefaultMuxLayout: " GRID "}).EffectiveDefaultMuxLayout(); got != ADEMuxLayoutGrid {
		t.Fatalf("EffectiveDefaultMuxLayout = %q, want grid", got)
	}

	ratioCases := []struct {
		in   float64
		want float64
	}{
		{0, DefaultADEAgentRatio},
		{-0.5, DefaultADEAgentRatio},
		{math.NaN(), DefaultADEAgentRatio},
		{math.Inf(1), DefaultADEAgentRatio},
		{math.Inf(-1), DefaultADEAgentRatio},
		{0.10, MinADEAgentRatio},
		{0.25, 0.25},
		{0.60, 0.60},
		{0.78, 0.78},
		{0.95, MaxADEAgentRatio},
	}
	for _, tc := range ratioCases {
		if got := (ADEConfig{AgentRatio: tc.in}).EffectiveAgentRatio(); got != tc.want {
			t.Fatalf("EffectiveAgentRatio(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}

	laneCases := []struct {
		in   int
		want int
	}{
		{0, DefaultADEMaxActiveLanes},
		{-4, DefaultADEMaxActiveLanes},
		{1, 1},
		{6, 6},
		{12, 12},
		{25, MaxADEMaxActiveLanes},
	}
	for _, tc := range laneCases {
		if got := (ADEConfig{MaxActiveLanes: tc.in}).EffectiveMaxActiveLanes(); got != tc.want {
			t.Fatalf("EffectiveMaxActiveLanes(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}

	if (ADEConfig{ShowSessionsSidebar: BoolPtr(false)}).EffectiveShowSessionsSidebar() {
		t.Fatal("expected EffectiveShowSessionsSidebar() == false when explicitly false")
	}

	for _, badDir := range []string{"", "   ", ".", "./", "/", "\\", "///", "..", "../outside", "sub/../outside", `sub\..\outside`, "wt\x00bad", "wt\nbad", "wt\rbad"} {
		if ValidADEWorktreeBaseDir(badDir) {
			t.Fatalf("ValidADEWorktreeBaseDir(%q) = true, want false", badDir)
		}
		if got := (ADEConfig{WorktreeBaseDir: badDir}).EffectiveWorktreeBaseDir(); got != DefaultADEWorktreeBaseDir {
			t.Fatalf("EffectiveWorktreeBaseDir(%q) = %q, want %q", badDir, got, DefaultADEWorktreeBaseDir)
		}
	}
	if got := (ADEConfig{WorktreeBaseDir: " custom/wt/ "}).EffectiveWorktreeBaseDir(); got != filepath.Clean("custom/wt") {
		t.Fatalf("EffectiveWorktreeBaseDir(custom/wt/) = %q, want %q", got, filepath.Clean("custom/wt"))
	}
	absWT := filepath.Join(t.TempDir(), "ade-worktrees")
	if !ValidADEWorktreeBaseDir(absWT) {
		t.Fatalf("ValidADEWorktreeBaseDir(%q) = false, want true", absWT)
	}
	if got := (ADEConfig{WorktreeBaseDir: absWT}).EffectiveWorktreeBaseDir(); got != filepath.Clean(absWT) {
		t.Fatalf("EffectiveWorktreeBaseDir(%q) = %q, want %q", absWT, got, filepath.Clean(absWT))
	}
}

func TestADELoadNormalizationAndWarnings(t *testing.T) {
	// 1. Missing config file returns defaults with no warnings.
	missingPath := filepath.Join(t.TempDir(), "missing.json")
	cfg, err := Load(missingPath)
	if err != nil {
		t.Fatalf("Load(missing) failed: %v", err)
	}
	if len(cfg.LoadWarnings) != 0 {
		t.Fatalf("expected 0 warnings for missing config, got %v", cfg.LoadWarnings)
	}
	if cfg.ADE.EffectiveDefaultStage() != ADEStageReview {
		t.Fatalf("unexpected defaults for missing config: ade=%+v", cfg.ADE)
	}

	// 2. Partial valid overrides normalize cleanly and preserve other defaults without warnings.
	partialPath := filepath.Join(t.TempDir(), "partial.json")
	partialJSON := `{
		"ade": {
			"defaultStage": " Review ",
			"autoSwitchReview": " AUTO ",
			"agentRatio": 0.64,
			"defaultMuxLayout": " Split-H ",
			"maxActiveLanes": 8,
			"showSessionsSidebar": false,
			"worktreeBaseDir": " .wt/ade/ "
		}
	}`
	if err := os.WriteFile(partialPath, []byte(partialJSON), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(partialPath)
	if err != nil {
		t.Fatalf("Load(partial) failed: %v", err)
	}
	if len(cfg.LoadWarnings) != 0 {
		t.Fatalf("expected 0 warnings for valid ADE config, got %v", cfg.LoadWarnings)
	}
	if cfg.ADE.DefaultStage != ADEStageReview ||
		cfg.ADE.AutoSwitchReview != ADEAutoSwitchReviewAuto ||
		cfg.ADE.AgentRatio != 0.64 ||
		cfg.ADE.DefaultMuxLayout != ADEMuxLayoutSplitH ||
		cfg.ADE.MaxActiveLanes != 8 ||
		cfg.ADE.EffectiveShowSessionsSidebar() ||
		cfg.ADE.WorktreeBaseDir != filepath.Clean(".wt/ade") {
		t.Fatalf("unexpected normalized ADE config: ade=%+v", cfg.ADE)
	}

	// 3. Explicit empty/zero values fall back to defaults without warnings.
	zeroPath := filepath.Join(t.TempDir(), "zero.json")
	zeroJSON := `{
		"ade": {
			"defaultStage": "",
			"autoSwitchReview": "",
			"agentRatio": 0,
			"defaultMuxLayout": "",
			"maxActiveLanes": 0,
			"worktreeBaseDir": ""
		}
	}`
	if err := os.WriteFile(zeroPath, []byte(zeroJSON), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(zeroPath)
	if err != nil {
		t.Fatalf("Load(zero) failed: %v", err)
	}
	if len(cfg.LoadWarnings) != 0 {
		t.Fatalf("expected 0 warnings for empty/zero defaults, got %v", cfg.LoadWarnings)
	}
	if cfg.ADE.DefaultStage != ADEStageReview ||
		cfg.ADE.AutoSwitchReview != ADEAutoSwitchReviewBadge ||
		cfg.ADE.AgentRatio != DefaultADEAgentRatio ||
		cfg.ADE.DefaultMuxLayout != ADEMuxLayoutFocused ||
		cfg.ADE.MaxActiveLanes != DefaultADEMaxActiveLanes ||
		!cfg.ADE.EffectiveShowSessionsSidebar() ||
		cfg.ADE.WorktreeBaseDir != DefaultADEWorktreeBaseDir {
		t.Fatalf("unexpected defaults for zero ADE config: ade=%+v", cfg.ADE)
	}

	// 4. Invalid ADE fields produce non-fatal LoadWarnings and fall back to defaults.
	invalidPath := filepath.Join(t.TempDir(), "invalid.json")
	invalidJSON := `{
		"ade": {
			"defaultStage": "bogus",
			"autoSwitchReview": "maybe",
			"agentRatio": 0.99,
			"defaultMuxLayout": "mosaic",
			"maxActiveLanes": 42,
			"worktreeBaseDir": "../outside"
		}
	}`
	if err := os.WriteFile(invalidPath, []byte(invalidJSON), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(invalidPath)
	if err != nil {
		t.Fatalf("Load(invalid ADE) must be non-fatal, got err: %v", err)
	}
	if len(cfg.LoadWarnings) != 6 {
		t.Fatalf("expected 6 LoadWarnings for 6 invalid fields, got %d: %v", len(cfg.LoadWarnings), cfg.LoadWarnings)
	}
	joined := strings.Join(cfg.LoadWarnings, "\n")
	for _, needle := range []string{"defaultStage", "autoSwitchReview", "agentRatio", "defaultMuxLayout", "maxActiveLanes", "worktreeBaseDir"} {
		if !strings.Contains(joined, needle) {
			t.Fatalf("expected LoadWarnings to mention %q, got:\n%s", needle, joined)
		}
	}
	if cfg.ADE.DefaultStage != ADEStageReview ||
		cfg.ADE.AutoSwitchReview != ADEAutoSwitchReviewBadge ||
		cfg.ADE.AgentRatio != DefaultADEAgentRatio ||
		cfg.ADE.DefaultMuxLayout != ADEMuxLayoutFocused ||
		cfg.ADE.MaxActiveLanes != DefaultADEMaxActiveLanes ||
		cfg.ADE.WorktreeBaseDir != DefaultADEWorktreeBaseDir {
		t.Fatalf("invalid ADE config did not fall back to defaults: ade=%+v", cfg.ADE)
	}

	// 5. Lower-bound / negative / nested traversal invalid values also warn and fall back.
	edgePath := filepath.Join(t.TempDir(), "edge.json")
	edgeJSON := `{
		"ade": {
			"agentRatio": 0.1,
			"maxActiveLanes": -2,
			"worktreeBaseDir": "sub/../escape"
		}
	}`
	if err := os.WriteFile(edgePath, []byte(edgeJSON), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(edgePath)
	if err != nil {
		t.Fatalf("Load(edge) failed: %v", err)
	}
	if len(cfg.LoadWarnings) != 3 {
		t.Fatalf("expected 3 warnings, got %d: %v", len(cfg.LoadWarnings), cfg.LoadWarnings)
	}
	if cfg.ADE.AgentRatio != DefaultADEAgentRatio ||
		cfg.ADE.MaxActiveLanes != DefaultADEMaxActiveLanes ||
		cfg.ADE.WorktreeBaseDir != DefaultADEWorktreeBaseDir {
		t.Fatalf("unexpected fallback values: %+v", cfg.ADE)
	}
}

func TestSaveADEConfigRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	initial := `{"tabSize":2,"future":{"keep":true}}`
	if err := os.WriteFile(path, []byte(initial), 0640); err != nil {
		t.Fatal(err)
	}

	// SaveADEConfig round-trip with full config.
	wantADE := ADEConfig{
		DefaultStage:        "code",
		AutoSwitchReview:    "auto",
		AgentRatio:          0.62,
		DefaultMuxLayout:    "grid",
		MaxActiveLanes:      10,
		ShowSessionsSidebar: BoolPtr(false),
		WorktreeBaseDir:     ".dodo-wt",
	}
	if err := SaveADEConfig(path, wantADE); err != nil {
		t.Fatalf("SaveADEConfig failed: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load after SaveADEConfig failed: %v", err)
	}
	if len(cfg.LoadWarnings) != 0 {
		t.Fatalf("unexpected warnings after SaveADEConfig: %v", cfg.LoadWarnings)
	}
	if cfg.ADE.DefaultStage != "code" ||
		cfg.ADE.AutoSwitchReview != "auto" ||
		cfg.ADE.AgentRatio != 0.62 ||
		cfg.ADE.DefaultMuxLayout != "grid" ||
		cfg.ADE.MaxActiveLanes != 10 ||
		cfg.ADE.EffectiveShowSessionsSidebar() ||
		cfg.ADE.WorktreeBaseDir != ".dodo-wt" ||
		cfg.TabSize != 2 {
		t.Fatalf("round-trip mismatch: tabSize=%d ade=%+v", cfg.TabSize, cfg.ADE)
	}

	// Unknown top-level keys and file permissions must be preserved.
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawMap); err != nil || len(rawMap["future"]) == 0 {
		t.Fatalf("SaveADEConfig dropped unknown keys: %s err=%v", string(raw), err)
	}
	if info, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0640) {
		t.Fatalf("SaveADEConfig changed file permissions: info=%v err=%v", info, err)
	}

	// SaveADEConfig rejects invalid fields without altering file contents.
	beforeBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	invalidConfigs := []ADEConfig{
		{DefaultStage: "invalid"},
		{AutoSwitchReview: "invalid"},
		{AgentRatio: 0.10},
		{AgentRatio: 0.90},
		{AgentRatio: -0.3},
		{AgentRatio: math.NaN()},
		{AgentRatio: math.Inf(1)},
		{DefaultMuxLayout: "invalid"},
		{MaxActiveLanes: -1},
		{MaxActiveLanes: 13},
		{WorktreeBaseDir: "   "},
		{WorktreeBaseDir: "."},
		{WorktreeBaseDir: "./"},
		{WorktreeBaseDir: "/"},
		{WorktreeBaseDir: `\`},
		{WorktreeBaseDir: "wt\nbad"},
		{WorktreeBaseDir: ".."},
		{WorktreeBaseDir: "../outside"},
		{WorktreeBaseDir: "a/../b"},
	}
	for i, bad := range invalidConfigs {
		if err := SaveADEConfig(path, bad); err == nil {
			t.Fatalf("case %d: SaveADEConfig(%+v) succeeded, want error", i, bad)
		}
	}
	afterBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(beforeBytes) != string(afterBytes) {
		t.Fatal("failed SaveADEConfig modified existing config file")
	}

	// Symlink preservation.
	link := filepath.Join(dir, "config-link.json")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	wantADE.DefaultStage = "review"
	if err := SaveADEConfig(link, wantADE); err != nil {
		t.Fatalf("SaveADEConfig via symlink failed: %v", err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("SaveADEConfig replaced symlink: err=%v", err)
	}
	cfg, err = Load(path)
	if err != nil || cfg.ADE.DefaultStage != ADEStageReview {
		t.Fatalf("expected symlink target updated to review, got %q err=%v", cfg.ADE.DefaultStage, err)
	}
}

func TestConfigExampleJSONLoadsCleanly(t *testing.T) {
	examplePath := filepath.Join("..", "..", "config.example.json")
	cfg, err := Load(examplePath)
	if err != nil {
		t.Fatalf("Load(config.example.json) failed: %v", err)
	}
	if len(cfg.LoadWarnings) != 0 {
		t.Fatalf("config.example.json produced LoadWarnings: %v", cfg.LoadWarnings)
	}
	if cfg.ADE.EffectiveDefaultStage() != ADEStageReview ||
		cfg.ADE.EffectiveAutoSwitchReview() != ADEAutoSwitchReviewBadge ||
		cfg.ADE.EffectiveAgentRatio() != DefaultADEAgentRatio ||
		cfg.ADE.EffectiveDefaultMuxLayout() != ADEMuxLayoutFocused ||
		cfg.ADE.EffectiveMaxActiveLanes() != DefaultADEMaxActiveLanes ||
		!cfg.ADE.EffectiveShowSessionsSidebar() ||
		cfg.ADE.EffectiveWorktreeBaseDir() != DefaultADEWorktreeBaseDir {
		t.Fatalf("unexpected ADE config in config.example.json: %+v", cfg.ADE)
	}
}
