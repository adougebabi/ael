// Package kb reads the project knowledge that lives in the repository:
// the direction anchor, specs, and the decisions and corrections that shape
// later coding work. The files are the only authority; everything here is a
// read-only projection of them.
package kb

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"
)

// Repository layout, relative to the project root.
const (
	Dir           = ".ael"
	DirectionFile = ".ael/direction.md"
	SpecsDir      = ".ael/specs"
	DecisionsDir  = ".ael/decisions"
)

// Kinds of knowledge documents.
const (
	KindDirection  = "direction"
	KindSpec       = "spec"
	KindDecision   = "decision"
	KindCorrection = "correction"
)

// Statuses. Proposals never live in the repository; they are held by the
// server until a human approves them and `ael sync` writes the file.
const (
	StatusCurrent    = "current"    // spec in force
	StatusAccepted   = "accepted"   // decision or correction in force
	StatusRejected   = "rejected"   // decision recorded with its rejection
	StatusSuperseded = "superseded" // replaced by SupersededBy
)

var allowedStatus = map[string][]string{
	KindDirection:  {StatusCurrent},
	KindSpec:       {StatusCurrent, StatusSuperseded},
	KindDecision:   {StatusAccepted, StatusRejected, StatusSuperseded},
	KindCorrection: {StatusAccepted, StatusSuperseded},
}

// Meta is the YAML front matter of a knowledge file. Every field is optional;
// defaults are derived from the file location.
type Meta struct {
	ID           string   `yaml:"id,omitempty" json:"id"`
	Title        string   `yaml:"title,omitempty" json:"title"`
	Kind         string   `yaml:"kind,omitempty" json:"kind"`
	Status       string   `yaml:"status,omitempty" json:"status"`
	Summary      string   `yaml:"summary,omitempty" json:"summary,omitempty"`
	Paths        []string `yaml:"paths,omitempty" json:"paths"`
	Date         string   `yaml:"date,omitempty" json:"date,omitempty"`
	SupersededBy string   `yaml:"superseded_by,omitempty" json:"superseded_by,omitempty"`
	Direction    []string `yaml:"direction,omitempty" json:"direction,omitempty"`
	Tasks        []string `yaml:"tasks,omitempty" json:"tasks,omitempty"`
}

// Doc is one knowledge file.
type Doc struct {
	Meta
	Path string `json:"path"` // slash path relative to the project root
	Hash string `json:"hash"` // sha256 of the raw file bytes
	Body string `json:"body"` // markdown without front matter
}

// Issue describes a file that could not be used, or a broken relation.
// Problems are reported rather than fatal so one bad file never hides the rest.
type Issue struct {
	Path    string `json:"path"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (i Issue) Error() string { return fmt.Sprintf("%s: %s: %s", i.Path, i.Code, i.Message) }

// Base is one consistent read of all knowledge in a checkout.
type Base struct {
	Direction *Direction `json:"direction,omitempty"`
	Docs      []Doc      `json:"docs"` // specs, decisions and corrections, sorted by path
	Issues    []Issue    `json:"issues"`
}

// Load reads all knowledge below root. It only fails on I/O errors that make
// the whole read unreliable; invalid files are reported as Issues.
func Load(root string) (*Base, error) { return LoadFS(os.DirFS(root)) }

// LoadFS reads knowledge from a file system rooted at the project root, for
// example a checkout or a snapshot the server holds in memory.
func LoadFS(fsys fs.FS) (*Base, error) {
	b := &Base{Docs: []Doc{}, Issues: []Issue{}}
	raw, err := fs.ReadFile(fsys, DirectionFile)
	switch {
	case err == nil:
		d, perr := Parse(DirectionFile, raw)
		if perr != nil {
			b.Issues = append(b.Issues, asIssue(DirectionFile, perr))
		} else {
			b.Direction = ParseDirection(d)
		}
	case !errors.Is(err, fs.ErrNotExist):
		return nil, err
	}
	for _, dir := range []string{SpecsDir, DecisionsDir} {
		if err := b.walk(fsys, dir); err != nil {
			return nil, err
		}
	}
	sort.Slice(b.Docs, func(i, j int) bool { return b.Docs[i].Path < b.Docs[j].Path })
	b.Issues = append(b.Issues, Validate(b.Docs)...)
	return b, nil
}

func (b *Base) walk(fsys fs.FS, dir string) error {
	return fs.WalkDir(fsys, dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == dir && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			b.Issues = append(b.Issues, Issue{p, "SYMLINK_IGNORED", "knowledge files must be regular files"})
			return nil
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".md") {
			return nil
		}
		raw, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		doc, perr := Parse(p, raw)
		if perr != nil {
			b.Issues = append(b.Issues, asIssue(p, perr))
			return nil
		}
		b.Docs = append(b.Docs, doc)
		return nil
	})
}

// IsKnowledgePath reports whether a slash path relative to the project root
// is a knowledge file that sync may read or write.
func IsKnowledgePath(p string) bool {
	if p != path.Clean(p) || strings.HasPrefix(p, "/") || strings.Contains(p, "..") || !strings.HasSuffix(p, ".md") {
		return false
	}
	return p == DirectionFile || strings.HasPrefix(p, SpecsDir+"/") || strings.HasPrefix(p, DecisionsDir+"/")
}

func asIssue(p string, err error) Issue {
	var issue Issue
	if errors.As(err, &issue) {
		return issue
	}
	return Issue{p, "INVALID_FILE", err.Error()}
}

var datePrefix = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})-`)

// Parse reads one knowledge file given its slash path relative to the
// project root. Defaults come from the location:
//
//	.ael/direction.md            kind direction
//	.ael/specs/a/b.md            kind spec, id "spec/a/b", status current
//	.ael/decisions/2026-...-x.md kind decision, id "decision/2026-...-x", status accepted
func Parse(rel string, raw []byte) (Doc, error) {
	rel = path.Clean(rel)
	doc := Doc{Path: rel, Hash: Hash(raw)}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if rest, ok := strings.CutPrefix(text, "---\n"); ok {
		front, body, found := strings.Cut(rest, "\n---\n")
		if !found {
			if f, isEnd := strings.CutSuffix(rest, "\n---"); isEnd {
				front, body, found = f, "", true
			}
		}
		if !found {
			return doc, Issue{rel, "UNTERMINATED_FRONT_MATTER", "front matter must end with a line containing ---"}
		}
		dec := yaml.NewDecoder(strings.NewReader(front))
		dec.KnownFields(true)
		if err := dec.Decode(&doc.Meta); err != nil && !errors.Is(err, io.EOF) {
			return doc, Issue{rel, "INVALID_FRONT_MATTER", err.Error()}
		}
		text = body
	}
	doc.Body = strings.TrimSpace(text)

	name := strings.TrimSuffix(path.Base(rel), ".md")
	var defaultKind, defaultID string
	switch {
	case rel == DirectionFile:
		defaultKind, defaultID = KindDirection, KindDirection
	case strings.HasPrefix(rel, SpecsDir+"/"):
		defaultKind, defaultID = KindSpec, "spec/"+strings.TrimSuffix(strings.TrimPrefix(rel, SpecsDir+"/"), ".md")
	case strings.HasPrefix(rel, DecisionsDir+"/"):
		defaultKind, defaultID = KindDecision, "decision/"+name
		if doc.Date == "" {
			if m := datePrefix.FindStringSubmatch(name); m != nil {
				doc.Date = m[1]
			}
		}
	default:
		return doc, Issue{rel, "OUTSIDE_KNOWLEDGE", "not under " + SpecsDir + " or " + DecisionsDir}
	}
	if doc.Kind == "" {
		doc.Kind = defaultKind
	}
	if doc.ID == "" {
		doc.ID = defaultID
	}
	if doc.Status == "" {
		doc.Status = allowedStatus[doc.Kind][0]
		if doc.SupersededBy != "" {
			doc.Status = StatusSuperseded
		}
	}
	if doc.Title == "" {
		doc.Title = headingTitle(withoutMigrationNote(doc.Body), name)
	}
	for i, p := range doc.Paths {
		doc.Paths[i] = cleanScope(p)
	}

	statuses, known := allowedStatus[doc.Kind]
	switch {
	case !known:
		return doc, Issue{rel, "UNKNOWN_KIND", doc.Kind}
	case defaultKind == KindDirection && doc.Kind != KindDirection,
		defaultKind == KindSpec && doc.Kind != KindSpec,
		defaultKind == KindDecision && doc.Kind != KindDecision && doc.Kind != KindCorrection:
		return doc, Issue{rel, "KIND_LOCATION_MISMATCH", fmt.Sprintf("kind %q does not belong in %s", doc.Kind, path.Dir(rel))}
	case !slices.Contains(statuses, doc.Status):
		return doc, Issue{rel, "INVALID_STATUS", fmt.Sprintf("kind %s allows %s, got %q", doc.Kind, strings.Join(statuses, "|"), doc.Status)}
	case (doc.Status == StatusSuperseded) != (doc.SupersededBy != ""):
		return doc, Issue{rel, "SUPERSESSION_STATUS", "status superseded and superseded_by must be set together"}
	}
	return doc, nil
}

// Validate checks relations across documents: unique ids and supersession
// chains that end at an existing document without cycles.
func Validate(docs []Doc) []Issue {
	issues := []Issue{}
	byID := map[string]Doc{}
	for _, d := range docs {
		if prev, dup := byID[d.ID]; dup {
			issues = append(issues, Issue{d.Path, "DUPLICATE_ID", fmt.Sprintf("%s already used by %s", d.ID, prev.Path)})
			continue
		}
		byID[d.ID] = d
	}
	for _, d := range docs {
		seen := map[string]bool{d.ID: true}
		for next := d.SupersededBy; next != ""; {
			if seen[next] {
				issues = append(issues, Issue{d.Path, "SUPERSESSION_CYCLE", next})
				break
			}
			seen[next] = true
			n, ok := byID[next]
			if !ok {
				issues = append(issues, Issue{d.Path, "SUPERSEDED_BY_MISSING", next})
				break
			}
			next = n.SupersededBy
		}
	}
	return issues
}

// Effective reports whether the document currently constrains work.
func (d Doc) Effective() bool {
	return d.Status == StatusCurrent || d.Status == StatusAccepted
}

// Get returns the document with the given id.
func (b *Base) Get(id string) (Doc, bool) {
	for _, d := range b.Docs {
		if d.ID == id {
			return d, true
		}
	}
	return Doc{}, false
}

// Applicable returns the effective documents that apply to work touching the
// given repository paths: documents without paths apply everywhere, others
// apply when a path overlaps in either direction (a spec for "web" applies to
// "web/src/App.vue", and work scoped to "web" sees the spec for "web/src").
// With no paths every effective document is returned.
func (b *Base) Applicable(paths []string) []Doc {
	out := []Doc{}
	for _, d := range b.Docs {
		if d.Effective() && Overlaps(d.Paths, paths) {
			out = append(out, d)
		}
	}
	return out
}

// Overlaps reports whether two path scopes intersect. An empty scope is global.
// A scope segment may be a glob such as "wake*.go" (path.Match syntax, one
// segment per pattern), so a spec can cover files by name prefix without
// claiming the whole directory.
func Overlaps(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return true
	}
	for _, x := range a {
		for _, y := range b {
			if scopeOverlaps(cleanScope(x), cleanScope(y)) {
				return true
			}
		}
	}
	return false
}

// scopeOverlaps compares two scopes segment by segment down to the shorter
// one: "web" contains "web/src/App.vue", and "core/wake*" overlaps
// "core/wakeup.go" and "core".
func scopeOverlaps(x, y string) bool {
	if x == "." || y == "." || x == y {
		return true
	}
	xs, ys := strings.Split(x, "/"), strings.Split(y, "/")
	for i := 0; i < len(xs) && i < len(ys); i++ {
		if !segmentMatches(xs[i], ys[i]) {
			return false
		}
	}
	return true
}

func segmentMatches(a, b string) bool {
	if a == b {
		return true
	}
	if ok, err := path.Match(a, b); err == nil && ok {
		return true
	}
	ok, err := path.Match(b, a)
	return err == nil && ok
}

// IsGlob reports whether a scope uses glob syntax.
func IsGlob(p string) bool { return strings.ContainsAny(p, "*?[") }

func cleanScope(p string) string {
	p = path.Clean(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(p)), "./"))
	return strings.TrimSuffix(p, "/")
}

// Search matches a case-insensitive substring against title, id, paths and
// body. Chinese text is not tokenized, so substring matching is deliberate.
func (b *Base) Search(query string) []Doc {
	q := strings.ToLower(strings.TrimSpace(query))
	out := []Doc{}
	for _, d := range b.Docs {
		hay := strings.ToLower(strings.Join([]string{d.ID, d.Title, d.Summary, strings.Join(d.Paths, " "), d.Body}, "\n"))
		if q == "" || strings.Contains(hay, q) {
			out = append(out, d)
		}
	}
	return out
}

// Hash is the content version used everywhere a file version is referenced.
func Hash(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Format renders a document back to file bytes: YAML front matter followed by
// the body. Defaults derivable from the location are still written explicitly
// so a file read on its own is unambiguous.
func Format(d Doc) []byte {
	var buf bytes.Buffer
	front, _ := yaml.Marshal(d.Meta)
	buf.WriteString("---\n")
	buf.Write(front)
	buf.WriteString("---\n\n")
	buf.WriteString(strings.TrimSpace(d.Body))
	buf.WriteString("\n")
	return buf.Bytes()
}

func headingTitle(body, fallback string) string {
	for _, line := range strings.Split(body, "\n") {
		if t, ok := strings.CutPrefix(line, "# "); ok && strings.TrimSpace(t) != "" {
			return strings.TrimSpace(t)
		}
	}
	return fallback
}

// Excerpt is a short plain-text preview of a body for list views.
func Excerpt(body string, limit int) string {
	words := strings.FieldsFunc(body, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("#`*|>", r) })
	out := []rune(strings.Join(words, " "))
	if len(out) > limit {
		return string(out[:limit]) + "…"
	}
	return string(out)
}
