package task

import (
	"database/sql"
	"fmt"
	"strings"
)

// A larger task is split into children. While any child is open the parent
// cannot be taken or verified; when the last child finishes with at least
// one done, the parent goes to verification as a whole. Children may have
// children of their own.

// kernelActor signs the state changes the kernel makes by itself.
var kernelActor = Actor{Name: "ael", Kind: Agent}

const parentExpr = "json_extract(body,'$.definition.parent')"

// childStats counts the children of the given parents, or of every parent
// in the project when ids is empty.
func childStats(q queryer, project string, ids ...string) (map[string]*Progress, error) {
	query := "SELECT " + parentExpr + ", status, COUNT(*) FROM tasks WHERE project=? AND COALESCE(" + parentExpr + ",'')<>''"
	args := []any{project}
	if len(ids) > 0 {
		query += " AND " + parentExpr + " IN (" + placeholders(len(ids)) + ")"
		for _, id := range ids {
			args = append(args, id)
		}
	}
	rows, err := q.Query(query+" GROUP BY 1, 2", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*Progress{}
	for rows.Next() {
		var parent, status string
		var n int
		if err := rows.Scan(&parent, &status, &n); err != nil {
			return nil, err
		}
		p := out[parent]
		if p == nil {
			p = &Progress{}
			out[parent] = p
		}
		p.Total += n
		switch Status(status) {
		case Done:
			p.Done += n
		case Cancelled:
			p.Cancelled += n
		default:
			p.Open += n
		}
	}
	return out, rows.Err()
}

// fill sets Children on tasks that have any.
func (b *Board) fill(q queryer, tasks ...*Task) error {
	if len(tasks) == 0 {
		return nil
	}
	ids := make([]string, len(tasks))
	for i, t := range tasks {
		ids[i] = t.ID
	}
	var stats map[string]*Progress
	var err error
	if len(ids) > 200 {
		stats, err = childStats(q, b.project)
	} else {
		stats, err = childStats(q, b.project, ids...)
	}
	if err != nil {
		return err
	}
	for _, t := range tasks {
		t.Children = stats[t.ID]
	}
	return nil
}

func openChildren(q queryer, project, id string) (int, error) {
	stats, err := childStats(q, project, id)
	if err != nil || stats[id] == nil {
		return 0, err
	}
	return stats[id].Open, nil
}

func (b *Board) noOpenChildren(q queryer, t *Task, what string) error {
	n, err := openChildren(q, b.project, t.ID)
	if err != nil {
		return err
	}
	if n > 0 {
		return errf(ErrState, "task %s still has %d open subtasks; %s after they finish", t.ID, n, what)
	}
	return nil
}

// checkParent validates that parent can hold child: it exists and is not
// child itself or one of child's descendants.
func checkParent(q queryer, project, child, parent string) (*Task, error) {
	if parent == child && child != "" {
		return nil, errf(ErrInvalid, "a task cannot be its own parent")
	}
	p, err := getTask(q, project, parent)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for up := p; up.Parent != ""; {
		if up.Parent == child && child != "" {
			return nil, errf(ErrInvalid, "task %s is inside %s; that would make a loop", parent, child)
		}
		if seen[up.Parent] {
			break
		}
		seen[up.Parent] = true
		if up, err = getTask(q, project, up.Parent); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// rollUp runs after a child finished: when the parent waits on its children
// and none are open any more, the parent goes to verification as a whole.
func (b *Board) rollUp(tx *sql.Tx, parentID string) error {
	p, err := getTask(tx, b.project, parentID)
	if err != nil {
		return err
	}
	switch p.Status {
	case Ready, Developing:
	case WaitingDecision, Draft:
		// Decide later: a draft is checked when confirmed, a waiting task
		// resumes into verification once its decisions are made.
		c, err := childStats(tx, b.project, parentID)
		if err != nil {
			return err
		}
		if x := c[parentID]; x != nil && x.Open == 0 && x.Done > 0 && p.Status == WaitingDecision {
			p.ResumeTo = Verifying
			return putTask(tx, b.project, p)
		}
		return nil
	default:
		return nil
	}
	stats, err := childStats(tx, b.project, parentID)
	if err != nil {
		return err
	}
	c := stats[parentID]
	if c == nil || c.Open > 0 {
		return nil
	}
	now := b.now()
	e := Event{Task: p.ID, At: now, Actor: kernelActor, Kind: "children_done", From: p.Status}
	if c.Done == 0 {
		e.From, e.Note = "", fmt.Sprintf("子任务都已取消（%d 个），大任务保持原状态，等人决定是否继续或取消", c.Cancelled)
		return addEvent(tx, b.project, e)
	}
	p.Status, p.Claim, p.UpdatedAt = Verifying, nil, now
	e.To = Verifying
	e.Note = fmt.Sprintf("子任务全部结束（完成 %d，取消 %d），进入整体验收", c.Done, c.Cancelled)
	if err := putTask(tx, b.project, p); err != nil {
		return err
	}
	return addEvent(tx, b.project, e)
}

// SetParent moves a task under another task, or to the top level with an
// empty parent. Only people restructure the tree; it changes no states, so
// it also works on finished tasks, for example to restore imported history.
func (b *Board) SetParent(id, parent string, actor Actor) (*Task, error) {
	if err := requireHuman(actor, "move a task to another parent"); err != nil {
		return nil, err
	}
	parent = strings.TrimSpace(parent)
	if cur, err := b.Get(id); err != nil || cur.Parent == parent {
		return cur, err // unchanged: no event, so re-running a migration stays quiet
	}
	var old string
	t, err := b.mutate(id, actor, "parent", func(tx *sql.Tx, t *Task, e *Event) error {
		if parent != "" {
			p, err := checkParent(tx, b.project, id, parent)
			if err != nil {
				return err
			}
			if t.Status.Open() {
				// Open work joins a parent only while that parent still waits
				// for its parts, as when splitting.
				switch p.Status {
				case Draft, Ready:
				case Developing:
					p.Status, p.Claim, p.UpdatedAt = Ready, nil, e.At
					if err := putTask(tx, b.project, p); err != nil {
						return err
					}
					if err := addEvent(tx, b.project, Event{Task: p.ID, At: e.At, Actor: actor, Kind: "split", From: Developing, To: Ready, Note: "移入子任务 " + id}); err != nil {
						return err
					}
				default:
					return errf(ErrState, "task %s is %s; unfinished work cannot be moved under it", p.ID, p.Status)
				}
			}
		}
		old = t.Parent
		e.Note = "上级任务：" + orNone(t.Parent) + " → " + orNone(parent)
		t.Parent = parent
		if old != "" && t.Status.Open() {
			// The old parent may have been waiting only for this task.
			return b.rollUpAfter(tx, t, old)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return t, b.fill(b.store.db, t)
}

// Children lists the direct children of a task, oldest first.
func (b *Board) Children(id string) ([]Task, error) {
	rows, err := b.store.db.Query("SELECT body FROM tasks WHERE project=? AND "+parentExpr+"=? ORDER BY created, id", b.project, id)
	if err != nil {
		return nil, err
	}
	tasks, err := scanTasks(rows)
	if err != nil {
		return nil, err
	}
	ptrs := make([]*Task, len(tasks))
	for i := range tasks {
		ptrs[i] = &tasks[i]
	}
	return tasks, b.fill(b.store.db, ptrs...)
}

func orNone(s string) string {
	if s == "" {
		return "无"
	}
	return s
}

// rollUpAfter stores t first so the old parent's counts no longer include it.
func (b *Board) rollUpAfter(tx *sql.Tx, t *Task, parentID string) error {
	if err := putTask(tx, b.project, t); err != nil {
		return err
	}
	return b.rollUp(tx, parentID)
}
