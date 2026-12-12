package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestReadReviewBase(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	run("init", "-q")
	write("a.txt", "staged\n")
	run("add", "a.txt")

	// No commits yet: the index is the baseline.
	if text, ok, err := ReadReviewBase(ctx, dir, "a.txt", false); err != nil || !ok || text != "staged\n" {
		t.Fatalf("index base = %q %v %v", text, ok, err)
	}
	run("commit", "-qm", "init")
	write("bin", "x\x00y")
	run("add", "bin")
	run("commit", "-qm", "bin")

	if text, ok, err := ReadReviewBase(ctx, dir, "a.txt", true); err != nil || !ok || text != "staged\n" {
		t.Fatalf("HEAD base = %q %v %v", text, ok, err)
	}
	if _, ok, err := ReadReviewBase(ctx, dir, "new.txt", true); err != nil || ok {
		t.Fatalf("absent path must be confirmed absent: %v %v", ok, err)
	}
	if _, ok, err := ReadReviewBase(ctx, dir, "bin", true); !errors.Is(err, ErrBaseNotText) || !ok {
		t.Fatalf("binary base: ok=%v err=%v", ok, err)
	}
	// A staged new file (absent from HEAD) uses its staged content.
	write("staged.txt", "in index\n")
	run("add", "staged.txt")
	write("staged.txt", "in index\nunstaged\n")
	if text, ok, err := ReadReviewBase(ctx, dir, "staged.txt", true); err != nil || !ok || text != "in index\n" {
		t.Fatalf("staged new file base = %q %v %v", text, ok, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := ReadReviewBase(cancelled, dir, "a.txt", true); err == nil {
		t.Fatal("a failed read must be an error, never \"absent\"")
	}
}
