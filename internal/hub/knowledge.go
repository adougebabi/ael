package hub

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing/fstest"
	"time"

	"ael/internal/kb"
	"ael/internal/task"
)

const (
	maxFileBytes     = 1 << 20
	maxSnapshotBytes = 32 << 20
)

// File is one knowledge file pushed by a checkout.
type File struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// Snapshot is one pushed state of a project's knowledge files.
type Snapshot struct {
	Seq      int64             `json:"seq"`
	Commit   string            `json:"commit"`
	PushedBy string            `json:"pushed_by"`
	At       time.Time         `json:"at"`
	Files    map[string]string `json:"files"` // path -> content hash
}

// Push stores the knowledge files of a checkout. Unchanged content does not
// create a new snapshot. The repository stays the authority; this is a mirror
// for the dashboard, reports and direction checks.
func (h *Hub) Push(project, commit string, files []File, by task.Actor) (*Snapshot, error) {
	if _, err := h.project(project); err != nil {
		return nil, err
	}
	total := 0
	set := map[string]string{}
	blobs := map[string][]byte{}
	for _, f := range files {
		if !kb.IsKnowledgePath(f.Path) {
			return nil, fail(400, "INVALID", "%s is not a knowledge file", f.Path)
		}
		if _, dup := set[f.Path]; dup {
			return nil, fail(400, "INVALID", "%s pushed twice", f.Path)
		}
		if len(f.Content) > maxFileBytes {
			return nil, fail(413, "TOO_LARGE", "%s exceeds %d bytes", f.Path, maxFileBytes)
		}
		total += len(f.Content)
		hash := kb.Hash([]byte(f.Content))
		set[f.Path] = hash
		blobs[hash] = []byte(f.Content)
	}
	if total > maxSnapshotBytes {
		return nil, fail(413, "TOO_LARGE", "knowledge exceeds %d bytes", maxSnapshotBytes)
	}
	latest, err := h.latestSnapshot(project)
	if err != nil {
		return nil, err
	}
	if latest != nil && mapsEqual(latest.Files, set) {
		return latest, nil
	}
	s := &Snapshot{Commit: strings.TrimSpace(commit), PushedBy: by.Name, At: h.Now(), Files: set}
	body, _ := json.Marshal(set)
	err = h.write(func(tx *sql.Tx) error {
		for hash, b := range blobs {
			if _, err := tx.Exec("INSERT OR IGNORE INTO blobs(hash, body) VALUES(?,?)", hash, b); err != nil {
				return err
			}
		}
		r, err := tx.Exec("INSERT INTO snapshots(project,commit_id,pushed_by,at,files) VALUES(?,?,?,?,?)", project, s.Commit, s.PushedBy, s.At.Format(stamp), string(body))
		if err != nil {
			return err
		}
		s.Seq, err = r.LastInsertId()
		return err
	})
	return s, err
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func (h *Hub) snapshots(project string, after int64) ([]Snapshot, error) {
	rows, err := h.db.Query("SELECT seq, commit_id, pushed_by, at, files FROM snapshots WHERE project=? AND seq>? ORDER BY seq", project, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Snapshot{}
	for rows.Next() {
		var s Snapshot
		var at, files string
		if err := rows.Scan(&s.Seq, &s.Commit, &s.PushedBy, &at, &files); err != nil {
			return nil, err
		}
		s.At = parseStamp(at)
		if err := json.Unmarshal([]byte(files), &s.Files); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (h *Hub) latestSnapshot(project string) (*Snapshot, error) {
	var seq int64
	err := h.db.QueryRow("SELECT seq FROM snapshots WHERE project=? ORDER BY seq DESC LIMIT 1", project).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	list, err := h.snapshots(project, seq-1)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

func (h *Hub) blob(hash string) ([]byte, error) {
	var b []byte
	err := h.db.QueryRow("SELECT body FROM blobs WHERE hash=?", hash).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fail(404, "NOT_FOUND", "content %s", hash)
	}
	return b, err
}

// Mirror is the latest pushed knowledge of a project, parsed.
type Mirror struct {
	Snapshot *Snapshot `json:"snapshot"`
	*kb.Base
}

// Knowledge returns the parsed mirror. A project that never synced has an
// empty base and no snapshot.
func (h *Hub) Knowledge(project string) (*Mirror, error) {
	s, err := h.latestSnapshot(project)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return &Mirror{Base: &kb.Base{Docs: []kb.Doc{}, Issues: []kb.Issue{}}}, nil
	}
	fsys := fstest.MapFS{}
	for p, hash := range s.Files {
		b, err := h.blob(hash)
		if err != nil {
			return nil, err
		}
		fsys[p] = &fstest.MapFile{Data: b, Mode: 0o644}
	}
	base, err := kb.LoadFS(fsys)
	if err != nil {
		return nil, err
	}
	return &Mirror{Snapshot: s, Base: base}, nil
}

func (h *Hub) checkDirection(project string, ids []string) string {
	m, err := h.Knowledge(project)
	if err != nil {
		return "方向锚点读取失败：" + err.Error()
	}
	if m.Direction == nil {
		return "项目还没有同步方向锚点"
	}
	if m.Direction.Unfilled() {
		return "方向锚点还是模板，没有填写"
	}
	for _, id := range ids {
		it, ok := m.Direction.Item(id)
		switch {
		case !ok:
			return fmt.Sprintf("方向条目 %s 不存在", id)
		case it.Excluded:
			return fmt.Sprintf("方向条目 %s 属于不做的事", id)
		}
	}
	return ""
}

// Proposal statuses.
const (
	ProposalOpen     = "open"     // waits for a person
	ProposalApproved = "approved" // waits for sync to write it
	ProposalRejected = "rejected"
	ProposalApplied  = "applied"
	ProposalStale    = "stale" // the file changed since the proposal was made
	// ProposalReplaced is an approved change a person's later save of the
	// same file took over; the dashboard edits on top of pending changes.
	ProposalReplaced = "replaced"
)

// Proposal sources.
const (
	SourceAgent      = "agent"
	SourceHuman      = "human"
	SourceDecision   = "decision"
	SourceCorrection = "correction"
)

// Proposal is a change to one knowledge file that is not in the repository yet.
type Proposal struct {
	ID     string `json:"id"`
	Path   string `json:"path"`
	Delete bool   `json:"delete,omitempty"`
	// Content is the complete new file.
	Content string `json:"content,omitempty"`
	// BaseHash is the file version the change was made against; empty means
	// the file must not exist yet.
	BaseHash string     `json:"base_hash"`
	Title    string     `json:"title"`
	Reason   string     `json:"reason,omitempty"`
	Source   string     `json:"source"`
	Task     string     `json:"task,omitempty"`
	Decision string     `json:"decision,omitempty"`
	Author   task.Actor `json:"author"`
	Status   string     `json:"status"`
	// Review keeps a person's own proposal open for review, for example a
	// spec a migration could not settle.
	Review   bool        `json:"review,omitempty"`
	Note     string      `json:"note,omitempty"` // reviewer note or why it went stale
	Reviewer *task.Actor `json:"reviewer,omitempty"`
	Commit   string      `json:"commit,omitempty"` // commit that applied it, when known
	Created  time.Time   `json:"created"`
	Updated  time.Time   `json:"updated"`
}

func (h *Hub) putProposal(tx *sql.Tx, project string, p *Proposal) error {
	body, _ := json.Marshal(p)
	_, err := tx.Exec(`INSERT INTO proposals(project,id,status,decision,created,body) VALUES(?,?,?,?,?,?)
ON CONFLICT(project,id) DO UPDATE SET status=excluded.status, body=excluded.body`, project, p.ID, p.Status, p.Decision, p.Created.Format(stamp), string(body))
	return err
}

func scanProposals(rows *sql.Rows) ([]Proposal, error) {
	defer rows.Close()
	out := []Proposal{}
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		var p Proposal
		if err := json.Unmarshal([]byte(body), &p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Proposals lists proposals with the given statuses, oldest first.
func (h *Hub) Proposals(project string, statuses ...string) ([]Proposal, error) {
	q := "SELECT body FROM proposals WHERE project=?"
	args := []any{project}
	if len(statuses) > 0 {
		q += " AND status IN (" + strings.TrimSuffix(strings.Repeat("?,", len(statuses)), ",") + ")"
		for _, s := range statuses {
			args = append(args, s)
		}
	}
	rows, err := h.db.Query(q+" ORDER BY created, id", args...)
	if err != nil {
		return nil, err
	}
	return scanProposals(rows)
}

// Proposal returns one proposal.
func (h *Hub) Proposal(project, id string) (*Proposal, error) {
	rows, err := h.db.Query("SELECT body FROM proposals WHERE project=? AND id=?", project, id)
	if err != nil {
		return nil, err
	}
	list, err := scanProposals(rows)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, fail(404, "NOT_FOUND", "proposal %s", id)
	}
	return &list[0], nil
}

// BaseContent returns the file content a proposal was made against.
func (h *Hub) BaseContent(p *Proposal) (string, error) {
	if p.BaseHash == "" {
		return "", nil
	}
	b, err := h.blob(p.BaseHash)
	return string(b), err
}

// Propose records a change to a knowledge file. A person's change is
// approved at once unless it asks for review; an agent's change waits in
// the inbox. Agents may not
// change the direction anchor; they raise a decision instead.
//
// A person's approved change replaces earlier approved, not yet written
// changes to the same file made against the same version: the new content
// is the whole file, and the dashboard edits on top of those changes.
// Otherwise sync would write the first and mark the second stale.
func (h *Hub) Propose(project string, p Proposal, by task.Actor) (*Proposal, error) {
	if _, err := h.project(project); err != nil {
		return nil, err
	}
	if !kb.IsKnowledgePath(p.Path) {
		return nil, fail(400, "INVALID", "%s is not a knowledge file", p.Path)
	}
	if by.Kind == task.Agent && p.Path == kb.DirectionFile {
		return nil, fail(403, "FORBIDDEN", "agents do not change the direction; raise a decision for a person instead")
	}
	if !p.Delete {
		if _, err := kb.Parse(p.Path, []byte(p.Content)); err != nil {
			return nil, fail(400, "INVALID_KNOWLEDGE", "%v", err)
		}
	} else {
		p.Content = ""
	}
	if strings.TrimSpace(p.Title) == "" {
		return nil, fail(400, "INVALID", "title is required")
	}
	if p.BaseHash == "" {
		m, err := h.Knowledge(project)
		if err != nil {
			return nil, err
		}
		if m.Snapshot != nil {
			p.BaseHash = m.Snapshot.Files[p.Path]
		}
	}
	if p.Delete && p.BaseHash == "" {
		return nil, fail(400, "INVALID", "%s does not exist", p.Path)
	}
	now := h.Now()
	p.Author, p.Created, p.Updated, p.Commit = by, now, now, ""
	switch {
	case p.Source == SourceDecision || p.Source == SourceCorrection:
	case by.Kind == task.Human:
		p.Source = SourceHuman
	default:
		p.Source = SourceAgent
	}
	p.Status, p.Reviewer, p.Note = ProposalOpen, nil, ""
	if by.Kind == task.Human && !p.Review {
		p.Status, p.Reviewer = ProposalApproved, &by
	}
	err := h.write(func(tx *sql.Tx) error {
		if p.Decision != "" {
			var n int
			if err := tx.QueryRow("SELECT COUNT(*) FROM proposals WHERE project=? AND decision=?", project, p.Decision).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				return fail(409, "EXISTS", "decision %s already has a proposal", p.Decision)
			}
		}
		id, err := nextID(tx, project, "proposal", "P")
		if err != nil {
			return err
		}
		p.ID = id
		if p.Status == ProposalApproved {
			if err := h.replaceApproved(tx, project, &p); err != nil {
				return err
			}
		}
		return h.putProposal(tx, project, &p)
	})
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (h *Hub) replaceApproved(tx *sql.Tx, project string, by *Proposal) error {
	rows, err := tx.Query("SELECT body FROM proposals WHERE project=? AND status=?", project, ProposalApproved)
	if err != nil {
		return err
	}
	earlier, err := scanProposals(rows)
	if err != nil {
		return err
	}
	for _, old := range earlier {
		if old.Path != by.Path || old.BaseHash != by.BaseHash {
			continue
		}
		old.Status, old.Note, old.Updated = ProposalReplaced, "被 "+by.ID+" 替换", by.Created
		if err := h.putProposal(tx, project, &old); err != nil {
			return err
		}
	}
	return nil
}

func (h *Hub) moveProposal(project, id string, from []string, fn func(p *Proposal) error) (*Proposal, error) {
	var out *Proposal
	err := h.write(func(tx *sql.Tx) error {
		var body string
		err := tx.QueryRow("SELECT body FROM proposals WHERE project=? AND id=?", project, id).Scan(&body)
		if errors.Is(err, sql.ErrNoRows) {
			return fail(404, "NOT_FOUND", "proposal %s", id)
		}
		if err != nil {
			return err
		}
		var p Proposal
		if err := json.Unmarshal([]byte(body), &p); err != nil {
			return err
		}
		if !slices.Contains(from, p.Status) {
			return fail(409, "WRONG_STATE", "proposal %s is %s", id, p.Status)
		}
		if err := fn(&p); err != nil {
			return err
		}
		p.Updated = h.Now()
		out = &p
		return h.putProposal(tx, project, &p)
	})
	return out, err
}

// Review approves or rejects an open proposal, or dismisses a stale one.
// The person may replace the content before approving.
func (h *Hub) Review(project, id string, approve bool, note string, content *string, by task.Actor) (*Proposal, error) {
	if by.Kind != task.Human {
		return nil, fail(403, "FORBIDDEN", "only a person reviews proposals")
	}
	from := []string{ProposalOpen}
	if !approve {
		from = append(from, ProposalStale) // dismiss a change that could not be written
	}
	return h.moveProposal(project, id, from, func(p *Proposal) error {
		p.Reviewer, p.Note = &by, note
		if !approve {
			p.Status = ProposalRejected
			return nil
		}
		if content != nil && !p.Delete {
			if _, err := kb.Parse(p.Path, []byte(*content)); err != nil {
				return fail(400, "INVALID_KNOWLEDGE", "%v", err)
			}
			p.Content = *content
		}
		p.Status = ProposalApproved
		return nil
	})
}

// Applied marks an approved proposal as written to the checkout by sync.
// A change already applied elsewhere and written again by a lagging
// checkout keeps its first record.
func (h *Hub) Applied(project, id, commit string) (*Proposal, error) {
	if p, err := h.Proposal(project, id); err == nil && p.Status == ProposalApplied {
		return p, nil
	}
	return h.moveProposal(project, id, []string{ProposalApproved}, func(p *Proposal) error {
		p.Status, p.Commit = ProposalApplied, strings.TrimSpace(commit)
		return nil
	})
}

// MarkStale records that sync could not apply a proposal because the file
// changed. A person redoes the change against the new version.
func (h *Hub) MarkStale(project, id, reason string) (*Proposal, error) {
	if p, err := h.Proposal(project, id); err == nil && p.Status == ProposalApplied {
		return p, nil // another checkout has it; this one changed the file since
	}
	return h.moveProposal(project, id, []string{ProposalApproved}, func(p *Proposal) error {
		p.Status, p.Note = ProposalStale, reason
		return nil
	})
}

// PersistDecision turns a decided decision marked persist into an approved
// proposal for a new file in .ael/decisions.
func (h *Hub) PersistDecision(project string, d *task.Decision) (*Proposal, error) {
	if !d.Persist || d.Status != task.DecisionDecided || d.DecidedAt == nil || d.DecidedBy == nil {
		return nil, nil
	}
	date := d.DecidedAt.UTC().Format("2006-01-02")
	name := fmt.Sprintf("%s-%s", date, strings.ToLower(d.ID))
	choice := d.Choice
	var body strings.Builder
	fmt.Fprintf(&body, "# %s\n\n", d.Question)
	if d.Context != "" {
		fmt.Fprintf(&body, "## 背景\n\n%s\n\n", d.Context)
	}
	if len(d.Options) > 0 {
		body.WriteString("## 选项\n\n")
		for _, o := range d.Options {
			mark := ""
			if o.Key == d.Choice {
				mark, choice = "（选定）", o.Title
			}
			fmt.Fprintf(&body, "- **%s**%s", o.Title, mark)
			if o.Detail != "" {
				fmt.Fprintf(&body, "：%s", o.Detail)
			}
			body.WriteString("\n")
		}
		body.WriteString("\n")
	}
	fmt.Fprintf(&body, "## 决定\n\n%s\n", choice)
	if d.Reason != "" {
		fmt.Fprintf(&body, "\n理由：%s\n", d.Reason)
	}
	fmt.Fprintf(&body, "\n由 %s 决定；提出者 %s。\n", d.DecidedBy.Name, d.AskedBy.Name)
	doc := kb.Doc{Meta: kb.Meta{ID: "decision/" + name, Title: d.Question, Kind: kb.KindDecision, Status: kb.StatusAccepted, Summary: choice, Date: date}, Body: body.String()}
	if d.Task != "" {
		doc.Tasks = []string{d.Task}
		if t, err := h.Board(project).Get(d.Task); err == nil {
			doc.Paths = t.Paths
			doc.Direction = t.Direction
		}
	}
	return h.Propose(project, Proposal{
		Path:     kb.DecisionsDir + "/" + name + ".md",
		Content:  string(kb.Format(doc)),
		Title:    "记录决策 " + d.ID + "：" + d.Question,
		Source:   SourceDecision,
		Task:     d.Task,
		Decision: d.ID,
	}, *d.DecidedBy)
}

// Correction is a person's record of the project drifting off course.
type Correction struct {
	Title string `json:"title"`
	// Drift says where the work went off course.
	Drift string `json:"drift"`
	// Cause says why it happened.
	Cause string `json:"cause"`
	// Lesson is what to do differently.
	Lesson string `json:"lesson"`
	// Rule is how the lesson lands in specs or the direction, if decided.
	Rule      string   `json:"rule,omitempty"`
	Paths     []string `json:"paths,omitempty"`
	Direction []string `json:"direction,omitempty"`
	Report    string   `json:"report,omitempty"`
}

// Correct records a correction as an approved proposal for a new file.
func (h *Hub) Correct(project string, c Correction, by task.Actor) (*Proposal, error) {
	if by.Kind != task.Human {
		return nil, fail(403, "FORBIDDEN", "only a person records corrections")
	}
	if strings.TrimSpace(c.Title) == "" || strings.TrimSpace(c.Drift) == "" || strings.TrimSpace(c.Cause) == "" {
		return nil, fail(400, "INVALID", "title, drift and cause are required")
	}
	now := h.Now()
	var seq string
	if err := h.write(func(tx *sql.Tx) (err error) { seq, err = nextID(tx, project, "correction", "c"); return }); err != nil {
		return nil, err
	}
	name := fmt.Sprintf("%s-%s", now.Format("2006-01-02"), seq)
	var body strings.Builder
	fmt.Fprintf(&body, "# %s\n\n## 偏在哪里\n\n%s\n\n## 为什么会偏\n\n%s\n", c.Title, c.Drift, c.Cause)
	if c.Lesson != "" {
		fmt.Fprintf(&body, "\n## 教训\n\n%s\n", c.Lesson)
	}
	if c.Rule != "" {
		fmt.Fprintf(&body, "\n## 落成的规则\n\n%s\n", c.Rule)
	}
	if c.Report != "" {
		fmt.Fprintf(&body, "\n来自周期报告 %s。\n", c.Report)
	}
	doc := kb.Doc{Meta: kb.Meta{ID: "decision/" + name, Title: c.Title, Kind: kb.KindCorrection, Status: kb.StatusAccepted, Summary: c.Lesson, Date: now.Format("2006-01-02"), Paths: c.Paths, Direction: c.Direction}, Body: body.String()}
	return h.Propose(project, Proposal{
		Path:    kb.DecisionsDir + "/" + name + ".md",
		Content: string(kb.Format(doc)),
		Title:   "纠偏：" + c.Title,
		Source:  SourceCorrection,
	}, by)
}

// Change is one knowledge file change between two snapshots.
type Change struct {
	Path     string `json:"path"`
	Change   string `json:"change"` // added, modified, removed
	ID       string `json:"id,omitempty"`
	Title    string `json:"title,omitempty"`
	Kind     string `json:"kind,omitempty"`
	Proposal string `json:"proposal,omitempty"`
}

// Evolution is one step in how the project's knowledge changed. It is built
// from the knowledge files only; task activity is not evolution.
type Evolution struct {
	Seq      int64     `json:"seq"`
	At       time.Time `json:"at"`
	Commit   string    `json:"commit"`
	PushedBy string    `json:"pushed_by"`
	Baseline bool      `json:"baseline,omitempty"`
	Files    int       `json:"files,omitempty"`
	Changes  []Change  `json:"changes"`
}

// EvolutionSince lists knowledge changes, newest first.
func (h *Hub) EvolutionSince(project string, since time.Time) ([]Evolution, error) {
	snaps, err := h.snapshots(project, 0)
	if err != nil {
		return nil, err
	}
	applied, err := h.Proposals(project, ProposalApplied)
	if err != nil {
		return nil, err
	}
	out := []Evolution{}
	var prev map[string]string
	for i, s := range snaps {
		e := Evolution{Seq: s.Seq, At: s.At, Commit: s.Commit, PushedBy: s.PushedBy, Changes: []Change{}}
		if i == 0 {
			e.Baseline, e.Files = true, len(s.Files)
		} else {
			paths := map[string]bool{}
			for p := range s.Files {
				paths[p] = true
			}
			for p := range prev {
				paths[p] = true
			}
			for p := range paths {
				old, now := prev[p], s.Files[p]
				c := Change{Path: p}
				switch {
				case old == now:
					continue
				case old == "":
					c.Change = "added"
				case now == "":
					c.Change = "removed"
				default:
					c.Change = "modified"
				}
				if now != "" {
					if raw, err := h.blob(now); err == nil {
						if d, err := kb.Parse(p, raw); err == nil {
							c.ID, c.Title, c.Kind = d.ID, d.Title, d.Kind
						}
					}
				}
				for _, ap := range applied {
					if ap.Path == p && (ap.Delete && now == "" || !ap.Delete && kb.Hash([]byte(ap.Content)) == now) {
						c.Proposal = ap.ID
					}
				}
				e.Changes = append(e.Changes, c)
			}
			sort.Slice(e.Changes, func(a, b int) bool { return e.Changes[a].Path < e.Changes[b].Path })
		}
		prev = s.Files
		if !e.At.Before(since) {
			out = append(out, e)
		}
	}
	slices.Reverse(out)
	return out, nil
}
