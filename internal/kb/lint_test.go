package kb

import (
	"fmt"
	"strings"
	"testing"
)

func findingCodes(fs []Finding) string {
	out := []string{}
	for _, f := range fs {
		out = append(out, f.Path+":"+f.Code)
	}
	return strings.Join(out, " ")
}

func lintDoc(t *testing.T, rel, raw string) Doc {
	t.Helper()
	d, err := Parse(rel, []byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestLint(t *testing.T) {
	files := []string{".ael/specs/web.md", ".ael/specs/core/a.md", "web/src/App.vue", "core/wakeup.go", "core/autonomy.go", "core/autonomy_policy.go", "docs/x.md"}
	for i := 0; i < 60; i++ {
		files = append(files, fmt.Sprintf("big/f%d.go", i))
	}
	long := strings.Repeat("规则文字", 30)
	docs := []Doc{
		lintDoc(t, ".ael/specs/web.md", "---\nsummary: 前端\npaths: [web/src, \"core/wake*\"]\n---\n# Web\n\n见 [a](core/a.md)、[站点](https://x.y)、[本节](#x)、[文档](../../docs/x.md#s)、[根](/docs/x.md)。\n\n```\n[代码里](nope.md)\n```\n"),
		lintDoc(t, ".ael/specs/core/a.md", "---\npaths: [core/autonomy, \"core/zzz*\", big]\n---\n# A\n\n迁移审阅说明\n\n[旧](legacy-0123456789ab.md)\n\n## 规则（2026-10-14）\n\n"+long+"\n\n## 规则（2026-10-14）\n\n"+long+"\n"),
		lintDoc(t, ".ael/decisions/2026-01-01-x.md", "---\npaths: [.]\n---\n# 决策 2026-01-01\n\n无。"),
	}
	got := Lint(docs, files)
	byCode := map[string][]Finding{}
	for _, f := range got {
		byCode[f.Code] = append(byCode[f.Code], f)
	}
	for code, n := range map[string]int{"PATH_MISSING": 2, "LINK_BROKEN": 1, "MIGRATION_RESIDUE": 1, "SUMMARY_MISSING": 1, "DATED_HEADING": 1, "DUPLICATE_SECTION": 1, "PATH_BROAD": 1} {
		if len(byCode[code]) != n {
			t.Errorf("%s: want %d, got %v", code, n, byCode[code])
		}
	}
	if len(got) != 8 {
		t.Errorf("unexpected findings: %s", findingCodes(got))
	}
	for _, f := range got {
		if f.Path == ".ael/specs/web.md" || strings.HasPrefix(f.Path, ".ael/decisions") && f.Code != "MIGRATION_RESIDUE" {
			t.Errorf("clean document flagged: %s", f)
		}
	}
	if m := byCode["PATH_MISSING"][0].Message; !strings.Contains(m, "写成 core/autonomy*") {
		t.Errorf("prefix hint: %s", m)
	}
	if m := byCode["LINK_BROKEN"][0].Message; !strings.Contains(m, "legacy-0123456789ab.md") {
		t.Errorf("broken link: %s", m)
	}
	if got[0].Level != LintError {
		t.Errorf("errors first within a file: %s", findingCodes(got))
	}
}

func TestLintSharedAndOne(t *testing.T) {
	files := []string{"a/x.go", "b/y.go"}
	var docs []Doc
	for _, n := range []string{"s1", "s2", "s3"} {
		docs = append(docs, lintDoc(t, ".ael/specs/"+n+".md", "---\nsummary: s\npaths: [b, a]\n---\n# "+n+"\n"))
	}
	if got := Lint(docs[:2], files); len(got) != 0 {
		t.Fatalf("two specs may share a scope: %s", findingCodes(got))
	}
	if got := Lint(docs, files); len(got) != 3 || got[0].Code != "PATHS_SHARED" || !strings.Contains(got[0].Message, "另外 2 份") {
		t.Fatalf("shared: %s", findingCodes(got))
	}
	p := lintDoc(t, ".ael/specs/s1.md", "---\nsummary: s\npaths: [a]\n---\n# s1\n")
	if got := LintOne(p, docs, files); len(got) != 0 {
		t.Fatalf("the proposal replaces its old version: %s", findingCodes(got))
	}
}

func TestCovers(t *testing.T) {
	for _, c := range []struct {
		scope, file string
		want        bool
	}{
		{".", "a/b", true}, {"a", "a/b", true}, {"a/b", "a/b", true}, {"a/b/c", "a/b", false},
		{"a/b*", "a/bc.go", true}, {"a/b*", "a/c.go", false}, {"ab", "abc/x", false},
	} {
		if got := Covers(c.scope, c.file); got != c.want {
			t.Errorf("Covers(%q, %q) = %v", c.scope, c.file, got)
		}
	}
}
