package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"ael/internal/kb"
)

// repoFiles lists the checkout's files as slash paths relative to root:
// tracked and untracked-but-not-ignored files from git, or a plain walk
// outside git.
func repoFiles(root string) ([]string, error) {
	git := func(args ...string) ([]string, error) {
		out, err := exec.Command("git", append([]string{"-C", root, "ls-files", "-z"}, args...)...).Output()
		if err != nil {
			return nil, err
		}
		list := []string{}
		for _, f := range bytes.Split(out, []byte{0}) {
			if len(f) > 0 {
				list = append(list, string(f))
			}
		}
		return list, nil
	}
	// One stat per file is slow on network file systems, so deleted files
	// still in the index come from git as well.
	if listed, err := git("--cached", "--others", "--exclude-standard"); err == nil {
		gone := map[string]bool{}
		if deleted, err := git("--deleted"); err == nil {
			for _, f := range deleted {
				gone[f] = true
			}
		}
		files := []string{}
		for _, f := range listed {
			if !gone[f] {
				gone[f] = true // also drops duplicates from unmerged entries
				files = append(files, f)
			}
		}
		sort.Strings(files)
		return files, nil
	}
	files := []string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(root, p)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	return files, err
}

// lintCheckout lints all knowledge in the checkout.
func lintCheckout(root string) ([]kb.Finding, error) {
	base, err := kb.Load(root)
	if err != nil {
		return nil, err
	}
	files, err := repoFiles(root)
	if err != nil {
		return nil, err
	}
	return kb.Lint(base.Docs, files), nil
}

func countLevels(fs []kb.Finding) (errs, warns int) {
	for _, f := range fs {
		if f.Level == kb.LintError {
			errs++
		} else {
			warns++
		}
	}
	return
}

// printFindings groups findings by file.
func printFindings(w io.Writer, fs []kb.Finding) {
	last := ""
	for _, f := range fs {
		if f.Path != last {
			fmt.Fprintf(w, "\n%s\n", f.Path)
			last = f.Path
		}
		mark := "警告"
		if f.Level == kb.LintError {
			mark = "错误"
		}
		fmt.Fprintf(w, "  %s %s：%s\n", mark, f.Code, f.Message)
	}
}

func specLint(e *Env, args []string) error {
	f := newFlags(e, "spec lint")
	codes := list{}
	f.Var(&codes, "code", "only report these codes, e.g. PATH_MISSING,LINK_BROKEN")
	pos, err := f.parse(args)
	if err != nil {
		return err
	}
	root, err := findRoot(e.Dir)
	if err != nil {
		return err
	}
	all, err := lintCheckout(root)
	if err != nil {
		return err
	}
	want := map[string]bool{}
	for _, p := range pos {
		if abs, err := filepath.Abs(filepath.Join(e.Dir, p)); err == nil {
			if r, err := filepath.Rel(root, abs); err == nil {
				p = filepath.ToSlash(r)
			}
		}
		want[strings.TrimSuffix(p, "/")] = true
	}
	findings := []kb.Finding{}
	for _, fd := range all {
		inScope := len(want) == 0
		for p := range want {
			if fd.Path == p || strings.HasPrefix(fd.Path, p+"/") {
				inScope = true
			}
		}
		if inScope && (len(codes) == 0 || containsFold(codes, fd.Code)) {
			findings = append(findings, fd)
		}
	}
	errs, warns := countLevels(findings)
	if f.json {
		if err := printJSON(e.Stdout, map[string]any{"findings": findings, "errors": errs, "warnings": warns}); err != nil {
			return err
		}
	} else {
		printFindings(e.Stdout, findings)
		files := map[string]bool{}
		for _, fd := range findings {
			files[fd.Path] = true
		}
		fmt.Fprintf(e.Stdout, "\n%d 个文件：%d 个错误，%d 个警告。\n", len(files), errs, warns)
	}
	if errs > 0 {
		return errors.New("规范检查有错误；规范变更用 ael spec propose 提交")
	}
	return nil
}

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

// lintProposal checks proposed content for one knowledge file against the
// rest of the checkout. Content that does not parse is left to the server,
// which refuses it with the parse error.
func lintProposal(root, rel string, raw []byte) ([]kb.Finding, error) {
	d, err := kb.Parse(rel, raw)
	if err != nil {
		return nil, nil
	}
	base, err := kb.Load(root)
	if err != nil {
		return nil, err
	}
	files, err := repoFiles(root)
	if err != nil {
		return nil, err
	}
	return kb.LintOne(d, base.Docs, files), nil
}
