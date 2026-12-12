package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/agent"
)

func newFSEnv(t *testing.T, files map[string]string) (string, *ExecContext) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return root, &ExecContext{Host: agent.NewLocalHostEnv(root, false, true), Mode: "auto", Reads: NewReadTracker()}
}

func run(t *testing.T, tool Tool, ec *ExecContext, args map[string]any) ToolOutput {
	t.Helper()
	raw, _ := json.Marshal(args)
	return tool.Execute(context.Background(), ec, raw)
}

func TestReadNumbersLinesAndPages(t *testing.T) {
	_, ec := newFSEnv(t, map[string]string{"a.txt": "one\ntwo\nthree\nfour\n"})
	out := run(t, ReadTool{}, ec, map[string]any{"file_path": "a.txt"})
	if out.IsError || out.Text != "     1\tone\n     2\ttwo\n     3\tthree\n     4\tfour\n" {
		t.Fatalf("unexpected read output: %q", out.Text)
	}
	out = run(t, ReadTool{}, ec, map[string]any{"file_path": "a.txt", "offset": 2, "limit": 2})
	if !strings.HasPrefix(out.Text, "     2\ttwo\n     3\tthree\n") || !strings.Contains(out.Text, "continue with offset=4") {
		t.Fatalf("unexpected paged output: %q", out.Text)
	}
	if out := run(t, ReadTool{}, ec, map[string]any{"file_path": "missing.txt"}); !out.IsError {
		t.Fatal("reading a missing file must fail")
	}
	if out := run(t, ReadTool{}, ec, map[string]any{"file_path": "../escape.txt"}); !out.IsError {
		t.Fatal("reading outside the workspace must be denied")
	}
}

func TestEditRequiresReadAndUniqueMatch(t *testing.T) {
	root, ec := newFSEnv(t, map[string]string{"m.go": "a := 1\nb := 1\nc := 2\n"})
	edit := map[string]any{"file_path": "m.go", "old_string": "c := 2", "new_string": "c := 3"}

	if out := run(t, EditTool{}, ec, edit); !out.IsError || !strings.Contains(out.Text, "not been read") {
		t.Fatalf("Edit before Read must be refused: %+v", out)
	}
	run(t, ReadTool{}, ec, map[string]any{"file_path": "m.go"})

	amb := map[string]any{"file_path": "m.go", "old_string": ":= 1", "new_string": ":= 9"}
	if out := run(t, EditTool{}, ec, amb); !out.IsError || !strings.Contains(out.Text, "matches 2 times") || !strings.Contains(out.Text, "lines 1, 2") {
		t.Fatalf("ambiguous Edit must be refused with locations: %+v", out)
	}
	if out := run(t, EditTool{}, ec, map[string]any{"file_path": "m.go", "old_string": "zzz", "new_string": "y"}); !out.IsError {
		t.Fatal("missing old_string must fail")
	}

	out := run(t, EditTool{}, ec, edit)
	if out.IsError || len(out.Diffs) != 1 || out.Diffs[0].Added != 1 || out.Diffs[0].Removed != 1 || !strings.Contains(out.Text, "     3\tc := 3") {
		t.Fatalf("unexpected Edit result: %+v", out)
	}
	// Consecutive edits work without re-reading (tracker follows our own writes).
	amb["replace_all"] = true
	if out := run(t, EditTool{}, ec, amb); out.IsError {
		t.Fatalf("replace_all Edit failed: %+v", out)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "m.go")); string(got) != "a := 9\nb := 9\nc := 3\n" {
		t.Fatalf("unexpected file content %q", got)
	}
}

func TestEditRefusesWhenFileChangedSinceRead(t *testing.T) {
	root, ec := newFSEnv(t, map[string]string{"f.txt": "hello\n"})
	run(t, ReadTool{}, ec, map[string]any{"file_path": "f.txt"})
	_ = os.WriteFile(filepath.Join(root, "f.txt"), []byte("hello world\n"), 0644)
	out := run(t, EditTool{}, ec, map[string]any{"file_path": "f.txt", "old_string": "hello", "new_string": "bye"})
	if !out.IsError || !strings.Contains(out.Text, "changed on disk") {
		t.Fatalf("stale Edit must be refused: %+v", out)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "f.txt")); string(got) != "hello world\n" {
		t.Fatalf("external change was clobbered: %q", got)
	}
}

func TestEditPreservesCRLFAndBOM(t *testing.T) {
	root, ec := newFSEnv(t, map[string]string{"w.txt": "\ufeffone\r\ntwo\r\n"})
	run(t, ReadTool{}, ec, map[string]any{"file_path": "w.txt"})
	if out := run(t, EditTool{}, ec, map[string]any{"file_path": "w.txt", "old_string": "two", "new_string": "2"}); out.IsError {
		t.Fatalf("Edit failed: %+v", out)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "w.txt")); string(got) != "\ufeffone\r\n2\r\n" {
		t.Fatalf("line endings/BOM not preserved: %q", got)
	}
}

func TestWriteCreatesAndGuardsOverwrite(t *testing.T) {
	root, ec := newFSEnv(t, map[string]string{"old.txt": "keep\n", "bin.dat": "a\x00b"})
	out := run(t, WriteTool{}, ec, map[string]any{"file_path": "sub/new.txt", "content": "x\ny\n"})
	if out.IsError || !strings.Contains(out.Text, "Created sub/new.txt (2 lines)") || len(out.Diffs) != 1 || out.Diffs[0].OldExists {
		t.Fatalf("unexpected create result: %+v", out)
	}
	if out := run(t, WriteTool{}, ec, map[string]any{"file_path": "old.txt", "content": "new\n"}); !out.IsError || !strings.Contains(out.Text, "not been read") {
		t.Fatalf("blind overwrite must be refused: %+v", out)
	}
	if out := run(t, WriteTool{}, ec, map[string]any{"file_path": "bin.dat", "content": "text"}); !out.IsError {
		t.Fatalf("overwriting a binary file must be refused: %+v", out)
	}
	run(t, ReadTool{}, ec, map[string]any{"file_path": "old.txt"})
	if out := run(t, WriteTool{}, ec, map[string]any{"file_path": "old.txt", "content": "new\n"}); out.IsError || !strings.Contains(out.Text, "Overwrote") {
		t.Fatalf("overwrite after Read failed: %+v", out)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "old.txt")); string(got) != "new\n" {
		t.Fatalf("unexpected content %q", got)
	}
	ro := &ExecContext{Host: agent.NewLocalHostEnv(root, true, true), Mode: "auto"}
	if out := run(t, WriteTool{}, ro, map[string]any{"file_path": "ro.txt", "content": "x"}); !out.IsError {
		t.Fatal("Write must fail on a read-only workspace")
	}
	if out := run(t, WriteTool{}, ec, map[string]any{"file_path": "../escape.txt", "content": "x"}); !out.IsError {
		t.Fatal("Write outside the workspace must be denied")
	}
}

func TestGlobMatching(t *testing.T) {
	cases := []struct {
		pat, name string
		want      bool
	}{
		{"*.go", "a/b/c.go", true},
		{"**/*.go", "c.go", true},
		{"**/*.go", "a/b/c.go", true},
		{"a/**/c.go", "a/c.go", true},
		{"a/*.go", "a/b/c.go", false},
		{"src/**", "src/x/y.ts", true},
		{"*_test.go", "pkg/x_test.go", true},
	}
	for _, c := range cases {
		if got := globMatch(c.pat, c.name); got != c.want {
			t.Errorf("globMatch(%q, %q) = %v, want %v", c.pat, c.name, got, c.want)
		}
	}
	_, ec := newFSEnv(t, map[string]string{"a.go": "", "pkg/b.go": "", "pkg/b.txt": ""})
	out := run(t, GlobTool{}, ec, map[string]any{"pattern": "**/*.go"})
	if out.Text != "a.go\npkg/b.go" {
		t.Fatalf("unexpected Glob output: %q", out.Text)
	}
	out = run(t, GlobTool{}, ec, map[string]any{"pattern": "*.go", "path": "pkg"})
	if out.Text != "pkg/b.go" {
		t.Fatalf("unexpected scoped Glob output: %q", out.Text)
	}
}

func TestGrepOutputModes(t *testing.T) {
	_, ec := newFSEnv(t, map[string]string{"a.go": "foo\nbar foo\n", "b.ts": "FOO\n", "c.txt": "nothing\n", "sub/.keep": ""})
	out := run(t, GrepTool{}, ec, map[string]any{"pattern": "fo+"})
	if out.IsError || out.Text != "a.go" {
		t.Fatalf("files_with_matches: %q", out.Text)
	}
	out = run(t, GrepTool{}, ec, map[string]any{"pattern": "foo", "ignore_case": true, "output_mode": "count"})
	if !strings.Contains(out.Text, "a.go:2") || !strings.Contains(out.Text, "b.ts:1") {
		t.Fatalf("count: %q", out.Text)
	}
	out = run(t, GrepTool{}, ec, map[string]any{"pattern": "foo", "output_mode": "content", "glob": "*.{go,ts}"})
	if !strings.Contains(out.Text, "a.go:2:bar foo") {
		t.Fatalf("content: %q", out.Text)
	}
	out = run(t, GrepTool{}, ec, map[string]any{"pattern": "foo", "path": "a.go", "output_mode": "count"})
	if out.Text != "a.go:2" {
		t.Fatalf("single-file path: %q", out.Text)
	}
	_ = os.WriteFile(filepath.Join(ec.Host.WorkspaceRoot(), "sub", "d.go"), []byte("foo\n"), 0644)
	out = run(t, GrepTool{}, ec, map[string]any{"pattern": "foo", "path": "sub"})
	if out.Text != "sub/d.go" {
		t.Fatalf("directory path: %q", out.Text)
	}
	if out := run(t, GrepTool{}, ec, map[string]any{"pattern": "zzz"}); out.IsError || !strings.Contains(out.Text, "No matches") {
		t.Fatalf("no-match: %+v", out)
	}
}
func TestSymlinkedRootShowsRelativePaths(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "ws")
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	_ = os.WriteFile(filepath.Join(real, "a.txt"), []byte("hit\n"), 0644)
	ec := &ExecContext{Host: agent.NewLocalHostEnv(link, false, true), Mode: "auto", Reads: NewReadTracker()}
	if out := run(t, ReadTool{}, ec, map[string]any{"file_path": "a.txt"}); out.Title != "Read a.txt" {
		t.Fatalf("Read title = %q", out.Title)
	}
	if out := run(t, EditTool{}, ec, map[string]any{"file_path": "a.txt", "old_string": "hit", "new_string": "hot"}); out.IsError {
		t.Fatal(out.Text)
	}
	if out := run(t, GlobTool{}, ec, map[string]any{"pattern": "*.txt"}); out.Text != "a.txt" {
		t.Fatalf("Glob = %q", out.Text)
	}
	if out := run(t, GrepTool{}, ec, map[string]any{"pattern": "hot"}); out.Text != "a.txt" {
		t.Fatalf("Grep = %q", out.Text)
	}
}

func TestReadPageBoundaries(t *testing.T) {
	for _, tc := range []struct {
		text          string
		offset, limit int
		want          string
	}{
		{"\n\nend", 2, 1, "     2\t\n\n(showing lines 2-2 of 3; continue with offset=3)"},
		{"a\n\n", 2, 1, "     2\t\n"},
		{"a\n\n", 3, 1, "(offset 3 is past end of file; file has 2 lines)"},
		{"a\nlast", 2, 1, "     2\tlast\n"},
		{strings.Repeat("中", 700), 1, 1, "     1\t" + strings.Repeat("中", 666) + "…\n"},
	} {
		if got, _ := formatLines(tc.text, tc.offset, tc.limit); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
	line := strings.Repeat("x", maxLineChars) + "\n"
	got, _ := formatLines(strings.Repeat(line, 40), 1, 40)
	if !strings.HasSuffix(got, "(showing lines 1-32 of 40; continue with offset=33)") {
		t.Errorf("bad byte limit: %q", got[len(got)-60:])
	}
}

func TestWriteCheckpointUsesGuardedBaseline(t *testing.T) {
	root, ec := newFSEnv(t, map[string]string{"a": "old\r\n"})
	run(t, ReadTool{}, ec, map[string]any{"file_path": "a"})
	ec.RecordBeforeWrite = func(path string, prev agent.DiskText) error {
		if path != filepath.Join(root, "a") || !prev.Exists || prev.Text != "old\n" {
			t.Fatalf("unexpected baseline %q %+v", path, prev)
		}
		return os.WriteFile(path, []byte("external"), 0644)
	}
	out := run(t, WriteTool{}, ec, map[string]any{"file_path": "a", "content": "new"})
	if !out.IsError || !strings.Contains(out.Title, "conflict") {
		t.Fatalf("expected write conflict, got %+v", out)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "a")); string(got) != "external" {
		t.Fatalf("external change lost: %q", got)
	}
}
