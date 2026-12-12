package review

import (
	"strings"
	"testing"
)

func TestCountChangesMatchesReview(t *testing.T) {
	texts := []string{"", "\n", "a", "a\n", "a\na\n", "a\nb\nc\n", "a\nc\nb\n", "b\n\na\nc\n", "中\n文"}
	for _, old := range texts {
		for _, next := range texts {
			want := ComputeDiff(old, next, 1)
			if a, r := CountChanges(old, next); a != want.Added || r != want.Removed {
				t.Errorf("%q -> %q: got +%d -%d, want +%d -%d", old, next, a, r, want.Added, want.Removed)
			}
		}
	}
	for _, large := range []string{strings.Repeat("a\n", MaxDiffLines+1), strings.Repeat("x", MaxDiffBytes+1)} {
		want := ComputeDiff(large, "a\n", 1)
		if a, r := CountChanges(large, "a\n"); a != want.Added || r != want.Removed {
			t.Errorf("large file got +%d -%d, want +%d -%d", a, r, want.Added, want.Removed)
		}
	}
}
