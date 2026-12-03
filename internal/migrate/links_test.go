package migrate

import (
	"strings"
	"testing"
)

func TestRelink(t *testing.T) {
	moved := map[string]string{
		".ael/knowledge/spec/legacy-a.md": ".ael/specs/backend/a.md",
		".ael/knowledge/spec/legacy-b.md": ".ael/specs/b.md",
	}
	in := strings.Join([]string{
		"[A](legacy-a.md) [A2](./legacy-a.md#x \"t\") [B](/.ael/knowledge/spec/legacy-b.md)",
		"[gone](legacy-zz.md) ![img](legacy-yy.md) [web](https://x.y/legacy-a.md) [here](#a) [mail](mailto:a@b)",
		"[readme](../../../README.md) [up](../../../../x.md)",
		"```",
		"[code](legacy-a.md)",
		"```",
	}, "\n")
	got, notes := Relink(in, ".ael/knowledge/spec/legacy-b.md", ".ael/specs/b.md", moved, nil)
	want := strings.Join([]string{
		"[A](backend/a.md) [A2](backend/a.md#x \"t\") [B](/.ael/specs/b.md)",
		"gone img [web](https://x.y/legacy-a.md) [here](#a) [mail](mailto:a@b)",
		"[readme](../../README.md) [up](../../../../x.md)",
		"```",
		"[code](legacy-a.md)",
		"```",
	}, "\n")
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	if len(notes) != 6 {
		t.Fatalf("notes: %q", notes)
	}
	if again, n := Relink(got, ".ael/specs/b.md", ".ael/specs/b.md", moved, nil); again != got || len(n) != 0 {
		t.Fatalf("relinking a file in place changes nothing: %q", n)
	}

	fixed := "[A](backend/a.md) [old](legacy-a.md)"
	exists := func(p string) bool { return p == ".ael/specs/backend/a.md" }
	if got, _ := Relink(fixed, ".ael/knowledge/spec/legacy-b.md", ".ael/specs/b.md", moved, exists); got != "[A](backend/a.md) [old](backend/a.md)" {
		t.Fatalf("links already fixed by hand stay: %s", got)
	}
}
