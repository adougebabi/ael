package cli

import (
	"fmt"
	"path"
	"sort"
	"strings"
	"unicode/utf8"

	"ael/internal/kb"
)

// mustReadMax caps the specs context names as required reading when they do
// not fit the budget; a longer list would be skimmed like the rest.
const mustReadMax = 3

// specMatch is how one applicable spec relates to the work paths.
type specMatch struct {
	dist   int    // scope distance in path segments; 0 is an exact hit
	glob   bool   // the closest hit came from a glob; an exact path ranks first at equal distance
	hits   int    // work file or directory names that appear in the spec's path, title or summary
	scopes int    // number of spec paths; fewer means a more focused spec
	reason string // why the spec applies, for people and agents
}

// globalDist ranks specs without paths after every scoped spec.
const globalDist = 1 << 20

// matchSpec scores a spec against the work paths. The closest pair of spec
// path and work path wins: a spec for "web/src/forms" is closer to
// "web/src/forms/Login.vue" than a spec for "web".
func matchSpec(d kb.Doc, paths []string) specMatch {
	m := specMatch{dist: globalDist, scopes: len(d.Paths), hits: nameHits(d, paths)}
	if len(d.Paths) == 0 {
		m.reason = "全局规范"
		return m
	}
	if len(paths) == 0 {
		m.dist, m.reason = 0, "paths: "+strings.Join(d.Paths, ", ")
		return m
	}
	for _, p := range d.Paths {
		for _, w := range paths {
			w = path.Clean(strings.TrimPrefix(strings.TrimSpace(w), "./"))
			if !kb.Overlaps([]string{p}, []string{w}) {
				continue
			}
			dist := depth(p) - depth(w)
			if dist < 0 {
				dist = -dist
			}
			if p == "." {
				dist = depth(w)
			}
			glob := kb.IsGlob(p)
			if dist > m.dist || dist == m.dist && (glob || !m.glob) {
				continue
			}
			m.dist, m.glob = dist, glob
			switch {
			case p == w:
				m.reason = "精确命中 " + p
			case glob && depth(p) == depth(w):
				m.reason = fmt.Sprintf("%s 匹配 %s", p, w)
			case p == "." || depth(p) < depth(w):
				m.reason = fmt.Sprintf("%s 覆盖 %s", p, w)
			default:
				m.reason = fmt.Sprintf("%s 在 %s 之内", p, w)
			}
		}
	}
	return m
}

func depth(p string) int {
	if p == "." || p == "" {
		return 0
	}
	return strings.Count(p, "/") + 1
}

// nameHits counts the names of the touched files and their directories that
// the spec names. Many projects give whole areas one broad scope, so this is
// what tells "autonomy.go" apart for "autonomy-contract.md" among specs whose
// paths are identical.
func nameHits(d kb.Doc, paths []string) int {
	hay := strings.ToLower(d.Path + "\n" + d.Title + "\n" + d.Summary)
	seen := map[string]bool{}
	n := 0
	for _, w := range paths {
		segs := strings.Split(path.Clean(w), "/")
		if len(segs) > 2 {
			segs = segs[len(segs)-2:]
		}
		for _, s := range segs {
			for _, word := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
				return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r > utf8.RuneSelf)
			}) {
				if utf8.RuneCountInString(word) < 3 || commonNames[word] || seen[word] {
					continue
				}
				seen[word] = true
				if strings.Contains(hay, word) {
					n++
				}
			}
		}
	}
	return n
}

// commonNames are path words that say nothing about a spec's subject.
var commonNames = map[string]bool{
	"src": true, "lib": true, "app": true, "apps": true, "pkg": true, "cmd": true, "internal": true,
	"index": true, "main": true, "test": true, "tests": true, "spec": true, "specs": true, "util": true, "utils": true,
	"common": true, "core": true, "packages": true, "components": true, "md": true,
	"go": true, "vue": true, "tsx": true, "jsx": true, "js": true, "ts": true, "py": true, "rs": true,
	"java": true, "css": true, "html": true, "json": true, "yaml": true, "yml": true,
}

// rankedSpec is an applicable spec with its match.
type rankedSpec struct {
	kb.Doc
	specMatch
}

// specFit is the result of fitting ranked specs into the budget.
type specFit struct {
	Full     []rankedSpec // included in full, closest first
	MustRead []rankedSpec // too long to include, but closer than something that was
	Listed   []rankedSpec // the rest, closest first
}

// fitSpecs ranks specs by closeness to the work and includes full text in
// rank order while it fits the budget. Ranking: scope distance, then names
// of the touched files the spec mentions, then fewer spec paths, then shorter
// body. A spec that does not fit but outranks an included one is required
// reading, so an agent never mistakes a short, loosely related spec for the
// one that governs its change.
func fitSpecs(specs []kb.Doc, paths []string, budget int) specFit {
	ranked := make([]rankedSpec, 0, len(specs))
	for _, d := range specs {
		ranked = append(ranked, rankedSpec{d, matchSpec(d, paths)})
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		a, b := ranked[i], ranked[j]
		switch {
		case a.dist != b.dist:
			return a.dist < b.dist
		case a.glob != b.glob:
			return !a.glob
		case a.hits != b.hits:
			return a.hits > b.hits
		case a.scopes != b.scopes:
			return a.scopes < b.scopes
		}
		return len(a.Body) < len(b.Body)
	})
	fit := specFit{Full: []rankedSpec{}, MustRead: []rankedSpec{}, Listed: []rankedSpec{}}
	used, lastFull := 0, -1
	full := make([]bool, len(ranked))
	for i, r := range ranked {
		if n := utf8.RuneCountInString(r.Body); used+n <= budget {
			used += n
			full[i] = true
			if r.dist < globalDist { // global specs rank last by design and outrank nothing
				lastFull = i
			}
		}
	}
	for i, r := range ranked {
		switch {
		case full[i]:
			fit.Full = append(fit.Full, r)
		case len(fit.MustRead) < mustReadMax && (i < lastFull || lastFull < 0 && len(fit.MustRead) == 0 && r.dist < globalDist):
			fit.MustRead = append(fit.MustRead, r)
		default:
			fit.Listed = append(fit.Listed, r)
		}
	}
	return fit
}

func docsOf(rs []rankedSpec) []kb.Doc {
	out := make([]kb.Doc, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.Doc)
	}
	return out
}
