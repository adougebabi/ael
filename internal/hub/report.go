package hub

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"ael/internal/kb"
	"ael/internal/task"
)

// TaskRef is a task as shown in a report.
type TaskRef struct {
	ID        string      `json:"id"`
	Title     string      `json:"title"`
	Status    task.Status `json:"status"`
	Summary   string      `json:"summary,omitempty"`
	Bounces   int         `json:"bounces,omitempty"`
	Direction []string    `json:"direction,omitempty"`
}

func ref(t task.Task) TaskRef {
	return TaskRef{ID: t.ID, Title: t.Title, Status: t.Status, Summary: t.Summary, Bounces: t.Bounces, Direction: t.Direction}
}

// ItemProgress is the work done and open for one direction item.
type ItemProgress struct {
	Item kb.DirectionItem `json:"item"`
	Done []TaskRef        `json:"done"`
	Open []TaskRef        `json:"open"`
}

// LoopStats counts what the loop did in the period.
type LoopStats struct {
	Created     int `json:"created"`
	Done        int `json:"done"`
	Bounces     int `json:"bounces"`
	Escalations int `json:"escalations"`
	HumanPassed int `json:"human_passed"`
	HumanBack   int `json:"human_back"`
}

// Report is a snapshot a person reads to judge whether the project drifts.
type Report struct {
	ID         string          `json:"id"`
	Created    time.Time       `json:"created"`
	By         string          `json:"by"`
	Since      time.Time       `json:"since"`
	Until      time.Time       `json:"until"`
	Direction  []ItemProgress  `json:"direction"`
	Unanchored []TaskRef       `json:"unanchored"`
	Drafts     []TaskRef       `json:"drafts"`
	Knowledge  []Evolution     `json:"knowledge"`
	Decided    []task.Decision `json:"decided"`
	OpenAsks   int             `json:"open_decisions"`
	Loop       LoopStats       `json:"loop"`
	// Signals are mechanical observations worth a person's look, not verdicts.
	Signals []string `json:"signals"`
}

// MakeReport builds and stores a report for work since the given time.
// Reports are made on request; nothing runs on a schedule.
func (h *Hub) MakeReport(project string, since time.Time, by task.Actor) (*Report, error) {
	if by.Kind != task.Human {
		return nil, fail(403, "FORBIDDEN", "reports are made by a person")
	}
	if _, err := h.project(project); err != nil {
		return nil, err
	}
	now := h.Now()
	if since.IsZero() || !since.Before(now) {
		since = now.AddDate(0, 0, -7)
	}
	r := &Report{Created: now, By: by.Name, Since: since, Until: now, Direction: []ItemProgress{}, Unanchored: []TaskRef{}, Drafts: []TaskRef{}, Decided: []task.Decision{}, Signals: []string{}}
	board := h.Board(project)
	mirror, err := h.Knowledge(project)
	if err != nil {
		return nil, err
	}

	events, err := board.Events("", since)
	if err != nil {
		return nil, err
	}
	touched := map[string]bool{}
	for _, e := range events {
		touched[e.Task] = true
		switch e.Kind {
		case "create":
			r.Loop.Created++
		case "back":
			r.Loop.Bounces++
			if e.Actor.Kind == task.Human {
				r.Loop.HumanBack++
			}
		case "verified":
			r.Loop.HumanPassed++
		}
		if e.To == task.Done {
			r.Loop.Done++
		}
		if e.To == task.WaitingDecision && e.Kind == "back" {
			r.Loop.Escalations++
		}
	}

	tasks, _, err := board.List(task.Filter{})
	if err != nil {
		return nil, err
	}
	var items []kb.DirectionItem
	if mirror.Direction != nil {
		items = mirror.Direction.Items
	} else {
		r.Signals = append(r.Signals, "项目还没有同步方向锚点")
	}
	progress := map[string]*ItemProgress{}
	for _, it := range items {
		r.Direction = append(r.Direction, ItemProgress{Item: it, Done: []TaskRef{}, Open: []TaskRef{}})
	}
	for i := range r.Direction {
		progress[r.Direction[i].Item.ID] = &r.Direction[i]
	}
	for _, t := range tasks {
		if t.Status == task.Draft {
			r.Drafts = append(r.Drafts, ref(t))
		}
		if !touched[t.ID] && !t.Status.Open() {
			continue
		}
		anchored := false
		for _, id := range t.Direction {
			p, ok := progress[id]
			if !ok {
				continue
			}
			if p.Item.Excluded {
				r.Signals = append(r.Signals, fmt.Sprintf("任务 %s 指向了不做的条目 %s", t.ID, id))
				continue
			}
			anchored = true
			if t.Status == task.Done && touched[t.ID] {
				p.Done = append(p.Done, ref(t))
			} else if t.Status.Open() {
				p.Open = append(p.Open, ref(t))
			}
		}
		if !anchored && touched[t.ID] && t.Status != task.Cancelled {
			r.Unanchored = append(r.Unanchored, ref(t))
		}
		if t.Bounces >= 2 && t.Status.Open() {
			r.Signals = append(r.Signals, fmt.Sprintf("任务 %s 已退回 %d 次", t.ID, t.Bounces))
		}
	}
	for _, p := range r.Direction {
		if !p.Item.Excluded && p.Item.Section != "" && len(p.Done) == 0 && len(p.Open) == 0 && isFocus(p.Item.Section) {
			r.Signals = append(r.Signals, fmt.Sprintf("近期重点 %s 在本期没有任何任务", p.Item.ID))
		}
	}
	if len(r.Unanchored) > 0 {
		r.Signals = append(r.Signals, fmt.Sprintf("%d 个任务对不上方向条目", len(r.Unanchored)))
	}

	if r.Knowledge, err = h.EvolutionSince(project, since); err != nil {
		return nil, err
	}
	decisions, err := board.Decisions("")
	if err != nil {
		return nil, err
	}
	for _, d := range decisions {
		switch {
		case d.Status == task.DecisionOpen:
			r.OpenAsks++
		case d.DecidedAt != nil && !d.DecidedAt.Before(since):
			r.Decided = append(r.Decided, d)
		}
	}

	err = h.write(func(tx *sql.Tx) error {
		id, err := nextID(tx, project, "report", "R")
		if err != nil {
			return err
		}
		r.ID = id
		body, _ := json.Marshal(r)
		_, err = tx.Exec("INSERT INTO reports(project,id,created,body) VALUES(?,?,?,?)", project, r.ID, r.Created.Format(stamp), string(body))
		return err
	})
	return r, err
}

func isFocus(section string) bool {
	return slices.Contains([]string{"近期重点", "重点", "Focus", "Current focus"}, section)
}

// Reports lists stored reports, newest first, without their bodies' details.
func (h *Hub) Reports(project string) ([]Report, error) {
	rows, err := h.db.Query("SELECT body FROM reports WHERE project=? ORDER BY created DESC", project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Report{}
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		var r Report
		if err := json.Unmarshal([]byte(body), &r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetReport returns one report.
func (h *Hub) GetReport(project, id string) (*Report, error) {
	var body string
	err := h.db.QueryRow("SELECT body FROM reports WHERE project=? AND id=?", project, id).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fail(404, "NOT_FOUND", "report %s", id)
	}
	if err != nil {
		return nil, err
	}
	var r Report
	return &r, json.Unmarshal([]byte(body), &r)
}
