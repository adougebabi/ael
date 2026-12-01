package main

import (
	"strings"
	"testing"

	"ael/internal/remote"
)

func TestPositionalTaskShorthand(t *testing.T) {
	for _, tc := range []struct {
		raw  []string
		cmd  string
		task string
	}{
		{[]string{"task", "show", "promise-tab", "--json"}, "task show", "promise-tab"},
		{[]string{"next", "promise-tab"}, "next", "promise-tab"},
		{[]string{"task", "tree", "parent-1"}, "task tree", "parent-1"},
		// An explicit flag wins; the stray word stays and is reported.
		{[]string{"task", "show", "a", "--task", "b"}, "task show a", "b"},
		// Commands that do not read one task are left alone.
		{[]string{"task", "list", "x"}, "task list x", ""},
		{[]string{"next"}, "next", ""},
	} {
		a := positionalTask(parse(tc.raw))
		if got := strings.Join(a.Words, " "); got != tc.cmd || a.get("task", "") != tc.task {
			t.Fatalf("%v: got cmd %q task %q, want %q %q", tc.raw, got, a.get("task", ""), tc.cmd, tc.task)
		}
	}
}

func TestRemoteExtraArgumentIsNotReportedAsUnsupportedCommand(t *testing.T) {
	_, err := remoteCommand("task list extra", parse([]string{"task", "list", "extra"}), remote.Binding{Schema: 1, APIProtocol: 1, SkillProtocol: 1, Profile: "p", ProjectID: "x"})
	if err == nil || !strings.HasPrefix(err.Error(), "UNEXPECTED_ARGUMENT") || !strings.Contains(err.Error(), "--task") {
		t.Fatalf("want UNEXPECTED_ARGUMENT with a flag hint, got %v", err)
	}
}
