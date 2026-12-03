package migrate

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// v2KnowledgeDir is where v2 kept knowledge records; a link into it that does
// not map to a migrated file leads to a record that was not carried over.
const v2KnowledgeDir = ".ael/knowledge/"

var (
	mdLink    = regexp.MustCompile(`(!?)\[([^\]]*)\]\(\s*(<?)([^)\s>]+)(>?)((?:\s+"[^"]*")?)\s*\)`)
	urlScheme = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:`)
)

// Relink rewrites the relative markdown links of a knowledge file that moved
// from `from` to `to` (slash paths relative to the project root):
//
//   - a link to another moved file points at its new location;
//   - a link to a v2 record that was not migrated becomes plain text, since
//     the target is only in Git history now;
//   - a link to any other repository file keeps pointing at that file, with
//     the relative path recomputed for the new location.
//
// Links in fenced code blocks, web links and in-page anchors are left alone.
// When exists is set, a link that already resolves to an existing file from
// the new location is kept, so text fixed by hand after the move is left
// alone. It returns the new text and one note per change.
func Relink(text, from, to string, moved map[string]string, exists func(string) bool) (string, []string) {
	var notes []string
	lines := strings.Split(text, "\n")
	fence := ""
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if fence == "" && (strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~")) {
			fence = t[:3]
			continue
		}
		if fence != "" {
			if strings.HasPrefix(t, fence) {
				fence = ""
			}
			continue
		}
		lines[i] = mdLink.ReplaceAllStringFunc(line, func(m string) string {
			g := mdLink.FindStringSubmatch(m)
			bang, label, open, target, close, title := g[1], g[2], g[3], g[4], g[5], g[6]
			if strings.HasPrefix(target, "#") || urlScheme.MatchString(target) {
				return m
			}
			file, suffix := target, ""
			if j := strings.IndexAny(target, "#?"); j >= 0 {
				file, suffix = target[:j], target[j:]
			}
			if file == "" {
				return m
			}
			rooted := strings.HasPrefix(file, "/")
			if exists != nil {
				here := path.Clean(strings.TrimPrefix(file, "/"))
				if !rooted {
					here = path.Join(path.Dir(to), file)
				}
				if exists(here) {
					return m
				}
			}
			old := path.Clean(strings.TrimPrefix(file, "/"))
			if !rooted {
				old = path.Join(path.Dir(from), file)
			}
			if old == ".." || strings.HasPrefix(old, "../") {
				return m // already outside the repository; nothing to anchor it to
			}
			dest := old
			if n, ok := moved[old]; ok {
				dest = n
			} else if strings.HasPrefix(old, v2KnowledgeDir) {
				notes = append(notes, fmt.Sprintf("去掉链接 %s（v2 记录没有迁移，原文在 Git 历史里）", target))
				return label
			}
			var nt string
			if rooted {
				nt = "/" + dest + suffix
			} else {
				nt = relPath(path.Dir(to), dest) + suffix
			}
			if nt == target {
				return m
			}
			notes = append(notes, fmt.Sprintf("%s → %s", target, nt))
			return bang + "[" + label + "](" + open + nt + close + title + ")"
		})
	}
	return strings.Join(lines, "\n"), notes
}

// relPath is the slash path from directory dir to file target.
func relPath(dir, target string) string {
	r, err := filepath.Rel(filepath.FromSlash(dir), filepath.FromSlash(target))
	if err != nil {
		return target
	}
	return filepath.ToSlash(r)
}
