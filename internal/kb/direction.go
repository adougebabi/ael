package kb

import (
	"regexp"
	"strings"
)

// Direction is the human-written anchor in .ael/direction.md.
//
// Level-2 headings are sections (for example 目标, 近期重点, 不做). Inside a
// section, a heading or a list item whose text starts with an id such as
// "F1" or "G2:" is an item that tasks can reference:
//
//	## 近期重点
//	- F1 规范可以在看板上审阅和编辑
//	### F2 验证可以批量处理
type Direction struct {
	Doc
	Items []DirectionItem `json:"items"`
}

// DirectionItem is one referenceable entry of the direction anchor.
type DirectionItem struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Section string `json:"section"`
	// Excluded marks items in a "not doing" section; work must not target them.
	Excluded bool `json:"excluded"`
}

var (
	itemLine    = regexp.MustCompile(`^(?:#{3,6}\s+|[-*+]\s+(?:\[[ xX]\]\s+)?)([A-Z]{1,3}\d{1,3})(?:[\s:：.、)）]+(.*))?$`)
	excludedSec = regexp.MustCompile(`(?i)不做|非目标|不在范围|out of scope|non-goals?|not doing`)
)

// ParseDirection extracts sections and items from the direction document.
func ParseDirection(d Doc) *Direction {
	dir := &Direction{Doc: d, Items: []DirectionItem{}}
	section := ""
	fenced := false
	seen := map[string]bool{}
	for _, line := range strings.Split(d.Body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			fenced = !fenced
			continue
		}
		if fenced {
			continue
		}
		if h, ok := strings.CutPrefix(trimmed, "## "); ok {
			section = strings.TrimSpace(h)
			continue
		}
		m := itemLine.FindStringSubmatch(trimmed)
		if m == nil || seen[m[1]] {
			continue
		}
		seen[m[1]] = true
		dir.Items = append(dir.Items, DirectionItem{
			ID:       m[1],
			Title:    strings.TrimSpace(m[2]),
			Section:  section,
			Excluded: excludedSec.MatchString(section),
		})
	}
	return dir
}

// Item returns the direction item with the given id.
func (d *Direction) Item(id string) (DirectionItem, bool) {
	if d == nil {
		return DirectionItem{}, false
	}
	for _, it := range d.Items {
		if it.ID == id {
			return it, true
		}
	}
	return DirectionItem{}, false
}

// placeholder matches item text that only says what to write, as the
// template from `ael init` does: "（项目要达成的结果）".
var placeholder = regexp.MustCompile(`^[（(][^（()）]*[)）]$`)

// Unfilled reports whether the direction has no real item a task could
// serve: no items outside the not-doing section, or only placeholder text.
// An unfilled direction is the init template, which must not steer work.
func (d *Direction) Unfilled() bool {
	if d == nil {
		return true
	}
	for _, it := range d.Items {
		if it.Excluded {
			continue
		}
		if t := strings.TrimSpace(it.Title); t != "" && !placeholder.MatchString(t) {
			return false
		}
	}
	return true
}

// Notice says what is wrong with the direction for planning work, or "".
func (d *Direction) Notice() string {
	switch {
	case d == nil:
		return "项目还没有方向（.ael/direction.md）。按方向建的任务都会成为草稿，请人先写方向。"
	case d.Unfilled():
		return "方向还是模板，没有填写（.ael/direction.md）。按方向建的任务都会成为草稿，请人先填写目标和近期重点。"
	}
	return ""
}
