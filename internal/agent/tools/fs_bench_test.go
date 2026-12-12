package tools

import (
	"strings"
	"testing"

	"dodo/internal/review"
)

func BenchmarkReadPage(b *testing.B) {
	text := strings.Repeat("example line\n", 100000)
	for b.Loop() {
		formatLines(text, 1, 50)
	}
}

func BenchmarkWriteStats(b *testing.B) {
	prefix := strings.Repeat("example line\n", 10000)
	for _, tc := range []struct{ name, old, new string }{
		{"Create", "", prefix},
		{"Edit", prefix + "old\n" + prefix, prefix + "new\n" + prefix},
	} {
		b.Run(tc.name, func(b *testing.B) {
			for b.Loop() {
				review.CountChanges(tc.old, tc.new)
			}
		})
	}
}
