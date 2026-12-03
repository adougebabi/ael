package hub

import (
	"slices"
	"sort"

	"ael/internal/kb"
)

// A project often has several checkouts — branches, worktrees, agents in
// containers — that all sync. An approved change is written by whichever
// checkout syncs first; the others still hold the version it replaced. Left
// alone, their next sync would push that old version back into the mirror
// and silently undo the change.
//
// catchUp finds the files a checkout still has in a version that an applied
// change replaced. For those files it returns the newer content for the
// mirror, and the change again for the checkout to write. A file that later
// moved on outside proposals (for example a direct commit) is left to the
// usual rule: the last sync wins.
func (h *Hub) catchUp(project string, files []File) ([]File, []Proposal, error) {
	applied, err := h.Proposals(project, ProposalApplied)
	if err != nil || len(applied) == 0 {
		return files, nil, err
	}
	latest, err := h.latestSnapshot(project)
	if err != nil {
		return nil, nil, err
	}
	sort.SliceStable(applied, func(i, j int) bool { return applied[i].Updated.Before(applied[j].Updated) })
	byPath := map[string][]Proposal{}
	for _, p := range applied {
		byPath[p.Path] = append(byPath[p.Path], p)
	}
	pushed := map[string]int{}
	for i, f := range files {
		pushed[f.Path] = i
	}
	var writes []Proposal
	var drop []string
	for path, chain := range byPath {
		last := chain[len(chain)-1]
		target := proposalTarget(last)
		// Versions this file went through before the last change; "" means
		// the file did not exist.
		older := map[string]bool{}
		for _, p := range chain {
			older[p.BaseHash] = true
			older[proposalTarget(p)] = true
		}
		delete(older, target)
		mirror := ""
		if latest != nil {
			mirror = latest.Files[path]
		}
		if mirror != target && !older[mirror] {
			continue // changed outside proposals since
		}
		cur := ""
		if i, ok := pushed[path]; ok {
			cur = kb.Hash([]byte(files[i].Content))
		}
		if cur == target || !older[cur] {
			continue
		}
		w := last
		w.BaseHash = cur
		writes = append(writes, w)
		switch i, ok := pushed[path]; {
		case last.Delete:
			drop = append(drop, path)
		case ok:
			files[i].Content = last.Content
		default:
			files = append(files, File{Path: path, Content: last.Content})
		}
	}
	if len(drop) > 0 {
		kept := files[:0]
		for _, f := range files {
			if !slices.Contains(drop, f.Path) {
				kept = append(kept, f)
			}
		}
		files = kept
	}
	sort.Slice(writes, func(i, j int) bool { return writes[i].Path < writes[j].Path })
	return files, writes, nil
}

// proposalTarget is the file version a proposal leaves; "" for a deletion.
func proposalTarget(p Proposal) string {
	if p.Delete {
		return ""
	}
	return kb.Hash([]byte(p.Content))
}
