package migrate

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"ael/internal/kb"
	"ael/internal/task"
)

// Target is the v3 server side of a migration.
type Target interface {
	// ImportTask must be idempotent by the task's Ref.
	ImportTask(in task.Imported) (id string, created bool, err error)
	// ProposeForReview puts a knowledge file into the inbox; it must not
	// duplicate an open proposal for the same path and title.
	ProposeForReview(path, content, title, reason string) (id string, err error)
	// SetParent puts a task under a larger task; setting the same parent
	// again changes nothing.
	SetParent(id, parent string) error
}

// Result reports what apply did.
type Result struct {
	Written       []string `json:"written"`
	Proposed      []string `json:"proposed"`
	TasksCreated  int      `json:"tasks_created"`
	TasksExisting int      `json:"tasks_existing"`
	TasksLinked   int      `json:"tasks_linked"`
	Removed       []string `json:"removed"`
	Entries       []string `json:"entries"`
}

// ParentLinks returns child → parent pairs between tasks of the same v2
// export, for projects migrated before apply restored the hierarchy.
func ParentLinks(tasks []V2Task) map[string]string {
	known := map[string]bool{}
	for _, t := range tasks {
		known[t.ID] = true
	}
	out := map[string]string{}
	for _, t := range tasks {
		if t.Parent != "" && t.Parent != t.ID && known[t.Parent] {
			out[t.ID] = t.Parent
		}
	}
	return out
}

// Apply carries out a reviewed plan. It refuses when the digest does not
// match or when the checkout changed since the plan was made. Running it
// again after a partial failure continues where it stopped.
func Apply(p *Plan, digest string, t Target, writeEntry func(path string) error) (*Result, error) {
	if p.Digest == "" || p.digest() != p.Digest {
		return nil, fmt.Errorf("the plan file was modified after it was made; make a new plan")
	}
	if digest != p.Digest {
		return nil, fmt.Errorf("digest %q does not match the plan (%s); apply only the plan you reviewed", digest, p.Digest)
	}
	root := p.Root
	if _, err := os.Stat(filepath.Join(root, ".ael", "project.json")); err != nil {
		return nil, fmt.Errorf("connect the checkout to a v3 server first: ael init --server URL --project ID, then ael login")
	}

	// Check everything before changing anything.
	for _, k := range p.Knowledge {
		if k.Action == ActSkip {
			continue
		}
		src := filepath.Join(root, filepath.FromSlash(k.From))
		raw, err := os.ReadFile(src)
		switch {
		case err == nil && kb.Hash(raw) != k.FromSum:
			return nil, fmt.Errorf("%s changed after the plan was made; make a new plan", k.From)
		case err != nil && !os.IsNotExist(err):
			return nil, err
		case os.IsNotExist(err) && k.Action == ActWrite:
			if cur, e := os.ReadFile(filepath.Join(root, filepath.FromSlash(k.To))); e != nil || string(cur) != k.Content {
				return nil, fmt.Errorf("%s is gone but %s was not written by this plan; make a new plan", k.From, k.To)
			}
		}
		if k.Action == ActWrite {
			if !kb.IsKnowledgePath(k.To) {
				return nil, fmt.Errorf("plan target %s is not a knowledge path", k.To)
			}
			if cur, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(k.To))); err == nil && string(cur) != k.Content {
				return nil, fmt.Errorf("%s already exists with other content; move it away or make a new plan", k.To)
			}
		}
	}
	for _, r := range p.Remove {
		if err := safeRel(r.Path); err != nil {
			return nil, err
		}
	}

	res := &Result{Written: []string{}, Proposed: []string{}, Removed: []string{}, Entries: []string{}}
	ids := map[string]string{}
	for _, ti := range p.Tasks {
		id, created, err := t.ImportTask(ti.Import)
		if err != nil {
			return res, fmt.Errorf("import %s: %w", ti.V2ID, err)
		}
		ids[ti.V2ID] = id
		if created {
			res.TasksCreated++
		} else {
			res.TasksExisting++
		}
	}
	for _, ti := range p.Tasks {
		if ti.V2Parent == "" || ids[ti.V2Parent] == "" {
			continue
		}
		if err := t.SetParent(ids[ti.V2ID], ids[ti.V2Parent]); err != nil {
			return res, fmt.Errorf("link %s under %s: %w", ti.V2ID, ti.V2Parent, err)
		}
		res.TasksLinked++
	}
	for _, k := range p.Knowledge {
		if k.Action != ActPropose {
			continue
		}
		id, err := t.ProposeForReview(k.To, k.Content, "v2 迁移待定："+k.Title, k.Reason)
		if err != nil {
			return res, fmt.Errorf("propose %s: %w", k.To, err)
		}
		res.Proposed = append(res.Proposed, id+" "+k.To)
	}
	for _, k := range p.Knowledge {
		if k.Action != ActWrite {
			continue
		}
		dst := filepath.Join(root, filepath.FromSlash(k.To))
		if cur, err := os.ReadFile(dst); err == nil && string(cur) == k.Content {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return res, err
		}
		if err := os.WriteFile(dst, []byte(k.Content), 0o644); err != nil {
			return res, err
		}
		res.Written = append(res.Written, k.To)
	}
	for _, r := range p.Remove {
		full := filepath.Join(root, filepath.FromSlash(r.Path))
		if _, err := os.Lstat(full); os.IsNotExist(err) {
			continue
		}
		if err := os.RemoveAll(full); err != nil {
			return res, err
		}
		res.Removed = append(res.Removed, r.Path)
		// Drop a skills directory the removal left empty (never anything else).
		if parent := filepath.Dir(full); filepath.Base(parent) == "skills" {
			os.Remove(parent) // fails harmlessly when not empty
		}
	}
	for _, e := range p.Entries {
		if err := writeEntry(filepath.Join(root, e)); err != nil {
			return res, err
		}
		res.Entries = append(res.Entries, e)
	}
	return res, nil
}

func safeRel(p string) error {
	clean := filepath.ToSlash(filepath.Clean(p))
	if p == "" || filepath.IsAbs(p) || clean == "." || clean == ".ael" || strings.HasPrefix(clean, "../") || clean == ".." || clean == ".git" || strings.HasPrefix(clean, ".git/") {
		return fmt.Errorf("refusing to remove %q", p)
	}
	for k := range keep {
		if clean == ".ael/"+k {
			return fmt.Errorf("refusing to remove %q", p)
		}
	}
	return nil
}
