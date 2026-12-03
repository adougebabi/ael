package kb

import (
	"fmt"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// Lint levels. Errors are facts that make a spec wrong as written (it covers
// nothing, a link leads nowhere); warnings are signs a spec will not be read.
const (
	LintError = "error"
	LintWarn  = "warn"
)

// Lint thresholds.
const (
	// LintMaxRunes is the size above which a spec no longer fits the default
	// context budget on its own.
	LintMaxRunes = 20000
	// A path is broad when it covers more than this share of the repository
	// and at least lintBroadMinFiles files.
	lintBroadShare    = 0.2
	lintBroadMinFiles = 50
	// lintSharedMin is how many specs must share identical paths before it is
	// reported; two specs with one scope is normal.
	lintSharedMin = 3
)

// Finding is one lint result.
type Finding struct {
	Path    string `json:"path"`
	Level   string `json:"level"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (f Finding) String() string {
	return fmt.Sprintf("%s [%s] %s: %s", f.Path, f.Level, f.Code, f.Message)
}

// Covers reports whether a scope contains a file path: every segment of the
// scope matches the file's leading segments (segments may be globs).
func Covers(scope, file string) bool {
	scope = cleanScope(scope)
	if scope == "." {
		return true
	}
	ss, fs := strings.Split(scope, "/"), strings.Split(file, "/")
	if len(ss) > len(fs) {
		return false
	}
	for i, s := range ss {
		if !segmentMatches(s, fs[i]) {
			return false
		}
	}
	return true
}

// Lint checks knowledge documents against the repository's files (slash
// paths relative to the project root, as `git ls-files` lists them).
// Documents are judged by what an agent gets from them in `ael context`:
// whether their paths select the right code, whether their links resolve,
// and whether they read as a current rule rather than a change log.
func Lint(docs []Doc, files []string) []Finding {
	out := []Finding{}
	l := newLinter(files)
	for _, d := range docs {
		out = append(out, l.doc(d)...)
	}
	out = append(out, sharedPaths(docs)...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].Level == LintError && out[j].Level != LintError
	})
	return out
}

// LintOne checks a single document, for example a proposal, against the
// others it will live with.
func LintOne(d Doc, others []Doc, files []string) []Finding {
	all := []Doc{d}
	for _, o := range others {
		if o.Path != d.Path {
			all = append(all, o)
		}
	}
	out := []Finding{}
	for _, f := range Lint(all, files) {
		if f.Path == d.Path {
			out = append(out, f)
		}
	}
	return out
}

type linter struct {
	files []string
	exist map[string]bool // files and every directory above them
}

func newLinter(files []string) *linter {
	l := &linter{files: files, exist: map[string]bool{".": true}}
	for _, f := range files {
		for p := f; p != "." && p != "/" && !l.exist[p]; p = path.Dir(p) {
			l.exist[p] = true
		}
	}
	return l
}

func (l *linter) doc(d Doc) []Finding {
	out := []Finding{}
	add := func(level, code, format string, args ...any) {
		out = append(out, Finding{d.Path, level, code, fmt.Sprintf(format, args...)})
	}
	for _, p := range d.Paths {
		n := 0
		for _, f := range l.files {
			if Covers(p, f) {
				n++
			}
		}
		switch {
		case n == 0 && IsGlob(p):
			add(LintError, "PATH_MISSING", "paths 条目 %s 匹配不到任何文件", p)
		case n == 0:
			hint := ""
			if l.prefixMatches(p) {
				hint = fmt.Sprintf("；如果想按文件名前缀匹配，写成 %s*", p)
			}
			add(LintError, "PATH_MISSING", "paths 条目 %s 不存在%s", p, hint)
		case p == ".": // an explicit global scope, like no paths at all
		case n >= lintBroadMinFiles && float64(n) > lintBroadShare*float64(len(l.files)):
			add(LintWarn, "PATH_BROAD", "paths 条目 %s 覆盖 %d 个文件（仓库的 %d%%），改这里任何文件都会带上这份规范；收窄到它真正约束的目录或文件", p, n, n*100/len(l.files))
		}
	}
	for _, target := range links(d.Body) {
		if !l.exist[resolveLink(d.Path, target)] {
			add(LintError, "LINK_BROKEN", "链接 %s 指向的文件不存在", target)
		}
	}
	if m := residue(d.Body); m != "" {
		add(LintWarn, "MIGRATION_RESIDUE", "含迁移残留 %q；迁移说明和原文引用不是规则，整理后删掉", m)
	}
	if d.Kind != KindSpec {
		return out
	}
	if strings.TrimSpace(d.Summary) == "" {
		add(LintWarn, "SUMMARY_MISSING", "front matter 没有 summary；规范只被列出时，context 只能显示正文开头")
	}
	if n := utf8.RuneCountInString(d.Body); n > LintMaxRunes {
		add(LintWarn, "TOO_LARGE", "%d 字，超过 %d；拆成几份范围更窄的规范，或删掉过时内容", n, LintMaxRunes)
	}
	if hs := datedHeadings(d.Body); len(hs) > 0 {
		add(LintWarn, "DATED_HEADING", "%d 个带日期的标题（如 %q）；规范只写现行规则，把变化合并进正文，历史留在 Git 和任务记录里", len(hs), hs[0])
	}
	for _, h := range duplicateSections(d.Body) {
		add(LintWarn, "DUPLICATE_SECTION", "小节 %q 重复出现，内容完全相同", h)
	}
	return out
}

// prefixMatches reports whether some file's name starts with the scope's
// last segment, which suggests the author meant a name prefix.
func (l *linter) prefixMatches(p string) bool {
	dir, base := path.Dir(p), path.Base(p)
	for _, f := range l.files {
		if Covers(dir, f) && strings.HasPrefix(strings.TrimPrefix(f, dir+"/"), base) {
			return true
		}
	}
	return false
}

func sharedPaths(docs []Doc) []Finding {
	groups := map[string][]string{}
	for _, d := range docs {
		if len(d.Paths) == 0 || d.Kind != KindSpec || !d.Effective() {
			continue
		}
		ps := append([]string(nil), d.Paths...)
		sort.Strings(ps)
		key := strings.Join(ps, "\n")
		groups[key] = append(groups[key], d.Path)
	}
	out := []Finding{}
	for key, members := range groups {
		if len(members) < lintSharedMin {
			continue
		}
		for _, m := range members {
			out = append(out, Finding{m, LintWarn, "PATHS_SHARED", fmt.Sprintf("和另外 %d 份规范的 paths 完全相同（%s）；context 无法区分它们，按各自实际约束的代码收窄", len(members)-1, strings.ReplaceAll(key, "\n", ", "))})
		}
	}
	return out
}

var (
	linkRe     = regexp.MustCompile(`\]\(\s*<?([^)\s>]+)>?(?:\s+"[^"]*")?\s*\)`)
	schemeRe   = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:`)
	headingRe  = regexp.MustCompile(`^#{1,6}\s+(.*)$`)
	dateRe     = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`)
	residueRes = []*regexp.Regexp{
		regexp.MustCompile(`迁移审阅说明`),
		regexp.MustCompile(`保留的原文`),
		regexp.MustCompile(`\.trellis/\S*`),
		regexp.MustCompile(`#sha256=[0-9a-f]{6,}`),
		regexp.MustCompile(`legacy-[0-9a-f]{6,}\.md`),
	}
)

// links returns the relative link targets in a markdown body, outside fenced
// code blocks. Web links, mail links and in-page anchors are skipped.
func links(body string) []string {
	out := []string{}
	for _, line := range proseLines(body) {
		for _, m := range linkRe.FindAllStringSubmatch(line, -1) {
			t := m[1]
			if strings.HasPrefix(t, "#") || schemeRe.MatchString(t) {
				continue
			}
			out = append(out, t)
		}
	}
	return out
}

// resolveLink turns a link target in the document at docPath into a slash
// path relative to the project root.
func resolveLink(docPath, target string) string {
	if i := strings.IndexAny(target, "#?"); i >= 0 {
		target = target[:i]
	}
	if u, err := url.PathUnescape(target); err == nil {
		target = u
	}
	if strings.HasPrefix(target, "/") {
		return path.Clean(strings.TrimPrefix(target, "/"))
	}
	return path.Join(path.Dir(docPath), target)
}

func residue(body string) string {
	for _, re := range residueRes {
		if m := re.FindString(body); m != "" {
			return m
		}
	}
	return ""
}

func datedHeadings(body string) []string {
	out := []string{}
	for _, line := range proseLines(body) {
		if m := headingRe.FindStringSubmatch(line); m != nil && dateRe.MatchString(m[1]) {
			out = append(out, strings.TrimSpace(m[1]))
		}
	}
	return out
}

// duplicateSections returns headings whose whole section (heading line and
// text up to the next heading of any level) appears more than once.
func duplicateSections(body string) []string {
	type section struct{ heading, text string }
	var secs []section
	var cur *section
	for _, line := range strings.Split(body, "\n") {
		if m := headingRe.FindStringSubmatch(line); m != nil {
			secs = append(secs, section{heading: strings.TrimSpace(m[1])})
			cur = &secs[len(secs)-1]
			continue
		}
		if cur != nil {
			cur.text += line + "\n"
		}
	}
	seen := map[string]bool{}
	reported := map[string]bool{}
	out := []string{}
	for _, s := range secs {
		text := strings.TrimSpace(s.text)
		if utf8.RuneCountInString(text) < 80 { // short or empty sections repeat legitimately
			continue
		}
		key := s.heading + "\n" + text
		if seen[key] && !reported[key] {
			reported[key] = true
			out = append(out, s.heading)
		}
		seen[key] = true
	}
	return out
}

// proseLines returns the body's lines outside fenced code blocks.
func proseLines(body string) []string {
	out := []string{}
	fence := ""
	for _, line := range strings.Split(body, "\n") {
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
		out = append(out, line)
	}
	return out
}
