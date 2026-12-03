package kb

import (
	"strings"
	"testing"
)

func TestDescribeAndMigratedTitle(t *testing.T) {
	raw := "---\npaths: [core]\n---\n\n# 迁移审阅说明\n\n目录示意中的 Vue 是旧称谓。\n\n依据：.trellis/spec/x.md#sha256=abcdef12\n\n## 保留的原文\n\n# Kev Decision Contract\n\n2026-10-14 amendment: apply [Tool](legacy-0123456789ab.md).\n\n[索引](index.md)\n\n```\ncode\n```\n\n| a | b |\n\n## Background\n\nOld history paragraph.\n\n### 1. Scope / Trigger\n\n- Trigger: a Kev decision is admitted.\n\n## Rules\n\nSomething else.\n"
	d, err := Parse(".ael/specs/backend/kev.md", []byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if d.Title != "Kev Decision Contract" {
		t.Fatalf("title skips the migration note: %q", d.Title)
	}
	if got := Describe(d, 80); got != "Trigger: a Kev decision is admitted." {
		t.Fatalf("describe prefers the scope: %q", got)
	}
	d.Body = strings.Replace(d.Body, "### 1. Scope / Trigger", "### Notes", 1)
	if got := Describe(d, 80); got != "Old history paragraph." {
		t.Fatalf("describe skips dated, citation, link-only, code and table paragraphs: %q", got)
	}
	d.Body = "# 表单\n\n## 范围\n\n登录和注册表单。\n"
	if got := Describe(d, 80); got != "登录和注册表单。" {
		t.Fatalf("chinese scope heading: %q", got)
	}
	d.Summary = "写好的摘要"
	if got := Describe(d, 80); got != "写好的摘要" {
		t.Fatalf("summary wins: %q", got)
	}
}
