package tools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/agent"
)

func TestNavigationRegistry(t *testing.T) {
	r := DefaultRegistry()
	for _, name := range []string{"ListDir", "Outline", "MultiEdit"} {
		tool, ok := r.Get(name)
		if !ok || !json.Valid(tool.Schema()) || !AllowedInMode(tool, "auto", false) {
			t.Fatalf("invalid tool %s", name)
		}
		for _, mode := range []string{"ask", "plan", "review"} {
			if AllowedInMode(tool, mode, false) != (name != "MultiEdit") {
				t.Errorf("%s in %s", name, mode)
			}
		}
	}
}

func TestListDirOneLevelAndPaging(t *testing.T) {
	_, ec := newFSEnv(t, map[string]string{"a/x": "x", "a/y": "y", "b": "b", ".c": "c"})
	first := run(t, ListDirTool{}, ec, map[string]any{"limit": 2})
	if first.IsError || first.Text != ".c\na/\n(1 more; continue with offset=3)" {
		t.Fatalf("%+v", first)
	}
	if out := run(t, ListDirTool{}, ec, map[string]any{"offset": 3}); out.Text != "b\n" {
		t.Fatalf("%+v", out)
	}
	if out := run(t, ListDirTool{}, ec, map[string]any{"path": "a"}); out.Text != "x\ny\n" {
		t.Fatalf("%+v", out)
	}
	if out := run(t, ListDirTool{}, ec, map[string]any{"path": ".."}); !out.IsError {
		t.Fatal("escaped workspace")
	}
}

func TestOutlineRangesAndReadGuard(t *testing.T) {
	_, ec := newFSEnv(t, map[string]string{"a.go": "package a\n\ntype Config struct{}\nfunc (c Config) Name() string {\n return \"hidden\"\n}\n", ".env": "KEY=private"})
	out := run(t, OutlineTool{}, ec, map[string]any{"file_path": "a.go"})
	if out.IsError || !strings.Contains(out.Text, "3-3\tstruct Config") || !strings.Contains(out.Text, "4-6\tmethod Config.Name()") || strings.Contains(out.Text, "hidden") {
		t.Fatalf("%+v", out)
	}
	if out := run(t, WriteTool{}, ec, map[string]any{"file_path": "a.go", "content": "x"}); !out.IsError {
		t.Fatal("outline allowed blind overwrite")
	}
	ec.SensitiveFilePolicy = "block"
	for _, p := range []string{".env", "../outside.go"} {
		if out := run(t, OutlineTool{}, ec, map[string]any{"file_path": p}); !out.IsError || !strings.Contains(out.Text, "blocked") && !strings.Contains(out.Text, "denied") {
			t.Fatalf("%+v", out)
		}
	}
}

func TestMultiEditSequentialOneSave(t *testing.T) {
	root, ec := newFSEnv(t, map[string]string{"a": "x\r\nx\r\n"})
	checkpoints := 0
	ec.RecordBeforeWrite = func(_ string, prev agent.DiskText) error {
		checkpoints++
		if prev.Text != "x\nx\n" {
			t.Fatal(prev)
		}
		return nil
	}
	args := map[string]any{"file_path": "a", "edits": []map[string]any{
		{"old_string": "x", "new_string": "y", "replace_all": true},
		{"old_string": "y\ny", "new_string": "z"},
	}}
	if out := run(t, MultiEditTool{}, ec, args); !out.IsError {
		t.Fatal("missing Read")
	}
	run(t, ReadTool{}, ec, map[string]any{"file_path": "a"})
	out := run(t, MultiEditTool{}, ec, args)
	if out.IsError || len(out.Diffs) != 1 || checkpoints != 1 || out.Diffs[0].NewText != "z\n" {
		t.Fatalf("%+v", out)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "a")); string(b) != "z\r\n" {
		t.Fatalf("%q", b)
	}
}

func TestMultiEditFailureDoesNotWrite(t *testing.T) {
	root, ec := newFSEnv(t, map[string]string{"a": "x y y"})
	run(t, ReadTool{}, ec, map[string]any{"file_path": "a"})
	ec.RecordBeforeWrite = func(string, agent.DiskText) error { t.Fatal("unexpected checkpoint"); return nil }
	for _, second := range []map[string]any{
		{"old_string": "missing", "new_string": "z"},
		{"old_string": "y", "new_string": "z"},
		{"old_string": "z"},
		{"old_string": "z", "new_string": nil},
	} {
		out := run(t, MultiEditTool{}, ec, map[string]any{"file_path": "a", "edits": []map[string]any{{"old_string": "x", "new_string": "z"}, second}})
		if !out.IsError || !strings.Contains(out.Text, "Edit 2") {
			t.Fatalf("%+v", out)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(root, "a")); string(b) != "x y y" {
		t.Fatal("partial edit")
	}
}

func TestMultiEditStaleAndSizeGuards(t *testing.T) {
	root, ec := newFSEnv(t, map[string]string{"a": strings.Repeat("x", 4096)})
	run(t, ReadTool{}, ec, map[string]any{"file_path": "a"})
	edit := map[string]any{"old_string": "x", "new_string": strings.Repeat("y", 4096), "replace_all": true}
	args := map[string]any{"file_path": "a", "edits": []any{edit}}
	if out := run(t, MultiEditTool{}, ec, args); !out.IsError || !strings.Contains(out.Text, "size limit") {
		t.Fatalf("unbounded replacement: %s", out.Title)
	}
	if err := os.WriteFile(filepath.Join(root, "a"), []byte("external"), 0644); err != nil {
		t.Fatal(err)
	}
	edit["old_string"] = "external"
	edit["new_string"] = "changed"
	if out := run(t, MultiEditTool{}, ec, args); !out.IsError || !strings.Contains(out.Text, "changed on disk") {
		t.Fatalf("stale update: %+v", out)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "a")); string(b) != "external" {
		t.Fatal("stale write")
	}
}

func TestEditRequiresExplicitDeletion(t *testing.T) {
	_, ec := newFSEnv(t, map[string]string{"a": "delete me"})
	run(t, ReadTool{}, ec, map[string]any{"file_path": "a"})
	args := map[string]any{"file_path": "a", "old_string": "delete me"}
	if out := run(t, EditTool{}, ec, args); !out.IsError {
		t.Fatal("missing replacement treated as deletion")
	}
	args["new_string"] = ""
	if out := run(t, EditTool{}, ec, args); out.IsError || len(out.Diffs) != 1 || out.Diffs[0].NewText != "" {
		t.Fatalf("explicit deletion: %+v", out)
	}
}
