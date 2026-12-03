package kb

import (
	"regexp"
	"strings"
)

// v2 migrated Trellis specs by prepending a review note and keeping the
// original below it:
//
//	# 迁移审阅说明
//	...
//	## 保留的原文
//	# Real Title
//
// The note is context for a person cleaning the spec up, not its title or
// subject, so titles and descriptions skip it.
const (
	migrationNoteHeading = "# 迁移审阅说明"
	migrationKeptHeading = "## 保留的原文"
)

// withoutMigrationNote returns the body after a v2 migration review note, or
// the body unchanged when it has none.
func withoutMigrationNote(body string) string {
	if !strings.HasPrefix(strings.TrimSpace(body), migrationNoteHeading) {
		return body
	}
	for _, sep := range []string{"\n" + migrationKeptHeading + "\n", "\n" + migrationKeptHeading} {
		if _, rest, ok := strings.Cut(body, sep); ok {
			return strings.TrimSpace(rest)
		}
	}
	return body
}

var (
	scopeHeading = regexp.MustCompile(`(?i)^#{2,6}\s+(?:\d+[.)]\s*)?(?:scope\b|适用范围|作用范围|范围|适用)`)
	datedStart   = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}\b`)
	linkOnly     = regexp.MustCompile(`^(?:[-*+]\s+)?(?:\[[^\]]*\]\([^)]*\)[\s,，、;；]*)+$`)
	listMarker   = regexp.MustCompile(`^(?:[-*+]|\d+[.)])\s+`)
	noiseLine    = regexp.MustCompile(`\.trellis/|#sha256=|legacy-[0-9a-f]{6,}\.md|^依据[:：]|^<!--`)
)

// Describe is a one-line description of a document for list views: its
// summary when it has one, otherwise the first paragraph that states a rule
// rather than history. It prefers the paragraph under a "Scope" heading and
// skips migration notes, dated amendments, citations, links-only lines,
// tables and code.
func Describe(d Doc, limit int) string {
	if s := strings.TrimSpace(d.Summary); s != "" {
		return s
	}
	body := withoutMigrationNote(d.Body)
	if strings.HasPrefix(body, "# ") {
		if _, rest, ok := strings.Cut(body, "\n"); ok {
			body = rest
		} else {
			body = ""
		}
	}
	paras := paragraphs(body)
	for i, p := range paras {
		if p.scope {
			for _, q := range paras[i+1:] {
				if q.heading {
					break
				}
				if q.useful {
					return Excerpt(q.text, limit)
				}
			}
		}
	}
	for _, p := range paras {
		if p.useful {
			return Excerpt(p.text, limit)
		}
	}
	return Excerpt(body, limit)
}

type paragraph struct {
	text    string
	heading bool // a heading line
	scope   bool // a heading that introduces the scope
	useful  bool // prose that can describe the document
}

func paragraphs(body string) []paragraph {
	var out []paragraph
	var cur []string
	flush := func() {
		if len(cur) == 0 {
			return
		}
		text := strings.Join(cur, " ")
		useful := !datedStart.MatchString(text) && !strings.HasPrefix(text, "|")
		for _, l := range cur {
			if noiseLine.MatchString(l) || linkOnly.MatchString(l) {
				useful = false
			}
		}
		out = append(out, paragraph{text: text, useful: useful})
		cur = nil
	}
	for _, line := range proseLines(body) {
		t := strings.TrimSpace(line)
		switch {
		case t == "":
			flush()
		case headingRe.MatchString(t):
			flush()
			out = append(out, paragraph{text: t, heading: true, scope: scopeHeading.MatchString(t)})
		default:
			cur = append(cur, listMarker.ReplaceAllString(t, ""))
		}
	}
	flush()
	return out
}
