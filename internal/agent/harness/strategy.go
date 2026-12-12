package harness

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"dodo/internal/acp"
	"dodo/internal/agent/llm"
	"dodo/internal/syntax"
)

const PromptVersion = "v2"

var taskWords = regexp.MustCompile(`[a-z0-9_]+`)

func taskGuide(mode, prompt string) string {
	lower := strings.ToLower(prompt)
	words := map[string]bool{}
	for _, word := range taskWords.FindAllString(lower, -1) {
		words[word] = true
	}
	for _, rule := range []struct{ terms, guide string }{
		{"review|审查|评审", "Review changed behavior and cite concrete findings with file and line evidence."},
		{"debug|diagnose|排查|调试", "State a falsifiable hypothesis, inspect diagnostics and test it."},
		{"refactor|重构", "Establish a behavior baseline and compare it after the refactor."},
		{"fix|bug|修复", "Reproduce the issue, isolate its cause and verify a minimal fix with a regression check."},
		{"implement|feature|实现|新增", "Check acceptance criteria, reuse existing interfaces and verify the user-facing path."},
		{"explore|explain|探索|解释", "Batch independent reads and cite the implementation behind each conclusion."},
	} {
		for _, term := range strings.Split(rule.terms, "|") {
			if words[term] || (term[0] >= utf8.RuneSelf && strings.Contains(lower, term)) || (mode == "review" && term == "review") {
				return "[Dodo " + PromptVersion + " guidance within the current mode] " + rule.guide
			}
		}
	}
	return ""
}

type symbolFile struct {
	hash        [32]byte
	size, mtime int64
	path        string
	names       []string
	refs        map[string]bool
}

var identifier = regexp.MustCompile(`[[:alpha:]_][[:alnum:]_]{2,}`)

// relatedFiles ranks a bounded local working set. The session's static
// repository map remains stable across turns for prefix caching.
func (s *Session) relatedFiles(ctx context.Context, prompt string, focus []string) string {
	if s.host.IsRemote() {
		return ""
	}
	root := s.host.WorkspaceRoot()
	ws := s.host.Backend()
	terms := map[string]bool{}
	for _, word := range identifier.FindAllString(prompt, 80) {
		terms[strings.ToLower(word)] = true
	}
	paths := map[string]bool{}
	for _, f := range focus {
		if m := referenceRange.FindStringSubmatch(f); m != nil {
			f = m[1]
		}
		paths[normalizeRelPath(root, f, false)] = true
	}
	for i, cp := range s.Checkpoints() {
		if i >= 3 {
			break
		}
		for f := range cp.Files {
			paths[normalizeRelPath(root, f, false)] = true
		}
	}
	if len(terms) == 0 && len(paths) == 0 {
		return ""
	}
	files, err := ws.ListFiles(ctx, root)
	if err != nil {
		return ""
	}
	type candidate struct {
		rel, abs string
		score    int
	}
	var candidates []candidate
	for _, f := range files {
		rel := normalizeRelPath(root, f, false)
		if !isCodeFileForRepoMap(rel) || acp.IsSensitiveReadPath(rel) {
			continue
		}
		score := 0
		if paths[rel] {
			score += 120
		}
		for path := range paths {
			if filepath.Dir(path) == filepath.Dir(rel) {
				score += 10
				break
			}
		}
		base := strings.TrimSuffix(filepath.Base(rel), filepath.Ext(rel))
		if terms[strings.ToLower(base)] {
			score += 35
		}
		for _, name := range s.symbols[rel].names {
			if terms[strings.ToLower(name)] {
				score += 20
				break
			}
		}
		candidates = append(candidates, candidate{rel, f, score})
	}
	rank := func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		return candidates[i].rel < candidates[j].rel
	}
	sort.Slice(candidates, rank)
	candidates = candidates[:min(256, len(candidates))]
	index := map[string]symbolFile{}
	guard := s.host.PathGuard()
	var seeds []symbolFile
	for i, c := range candidates {
		if ctx.Err() != nil {
			return ""
		}
		path, err := guard.ResolveRead(ctx, root, c.abs)
		if err != nil || acp.IsSensitiveReadPath(normalizeRelPath(root, path, false)) {
			continue
		}
		stat, err := ws.Stat(ctx, path)
		if err != nil || !stat.IsRegular {
			continue
		}
		entry, ok := s.symbols[c.rel]
		if !ok || entry.path != path || entry.size != stat.Size || entry.mtime != stat.ModTimeUnixNano || stat.ModTimeUnixNano == 0 {
			data, err := ws.ReadPreview(ctx, path, 48*1024)
			if err != nil {
				continue
			}
			sum := sha256.Sum256(data.Data)
			if !ok || entry.hash != sum {
				entry = symbolFile{hash: sum, refs: map[string]bool{}}
				for _, decl := range syntax.ScanCodeDeclarations(path, data.Data) {
					// Outline names can include a signature, while references are identifiers.
					name, _, _ := strings.Cut(decl.Name, "(")
					if !decl.IsLocal && len(name) > 2 {
						entry.names = append(entry.names, name)
					}
				}
				for _, word := range identifier.FindAllString(string(data.Data), 1500) {
					entry.refs[strings.ToLower(word)] = true
				}
				for _, name := range entry.names {
					delete(entry.refs, strings.ToLower(name))
				}
			}
			entry.size, entry.mtime, entry.path = stat.Size, stat.ModTimeUnixNano, path
		}
		index[c.rel] = entry
		for _, name := range entry.names {
			if terms[strings.ToLower(name)] {
				candidates[i].score += 60
				break
			}
		}
		if candidates[i].score >= 35 && len(seeds) < 12 {
			seeds = append(seeds, entry)
		}
	}
	s.symbols = index
	for i, c := range candidates {
		entry := index[c.rel]
		for _, seed := range seeds {
			for _, name := range entry.names {
				if seed.refs[strings.ToLower(name)] {
					candidates[i].score += 15
					break
				}
			}
			for _, name := range seed.names {
				if entry.refs[strings.ToLower(name)] {
					candidates[i].score += 8
					break
				}
			}
		}
	}
	sort.Slice(candidates, rank)
	var lines []string
	budget := 480
	for _, c := range candidates {
		if c.score < 15 || len(lines) >= 8 {
			break
		}
		entry, ok := index[c.rel]
		if !ok {
			continue
		}
		line := fmt.Sprintf("%s: %s", c.rel, strings.Join(entry.names[:min(6, len(entry.names))], ", "))
		if n := llm.EstimateTokens(line); n <= budget {
			lines = append(lines, line)
			budget -= n
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return "[Potentially related files, verify with Read]\n" + strings.Join(lines, "\n")
}
