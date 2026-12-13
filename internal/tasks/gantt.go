package tasks

import (
	"sort"
)

// GanttRow is one timeline row in tree order. EffectiveStart/Finish are the
// row's display window: the task's own planned dates when set, otherwise
// derived from its descendants (earliest start → latest finish/due).
// Derived is true when the window came from children, not user input.
type GanttRow struct {
	Task            Task    `json:"task"`
	Depth           int     `json:"depth"`
	HasChildren     bool    `json:"hasChildren"`
	EffectiveStart  *string `json:"effectiveStart"`
	EffectiveFinish *string `json:"effectiveFinish"`
	Derived         bool    `json:"derived"`
	// Progress: completeness from subtasks (not elapsed time).
	ChildCount          int `json:"childCount"`
	CompletedChildCount int `json:"completedChildCount"`
}

// DepEdge is a finish-to-start dependency: From must finish before To starts.
type DepEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// GanttView is the full payload for a Gantt chart.
type GanttView struct {
	Rows  []GanttRow `json:"rows"`
	Edges []DepEdge  `json:"edges"`
}

// Gantt returns tree-ordered rows for a list (or all lists when nil).
// Only branches carrying at least one date or milestone are included.
// Parent rows derive their window from children when their own planned
// dates are unset — derived windows are flagged, never written back.
func (s *Service) Gantt(listID *string) (GanttView, error) {
	var gv GanttView
	all, err := s.tasksForGantt(listID)
	if err != nil {
		return gv, err
	}
	children := map[string][]Task{}
	visible := map[string]bool{}
	for _, t := range all {
		visible[t.ID] = true
	}
	var roots []Task
	for _, t := range all {
		if t.ParentID == nil || !visible[*t.ParentID] {
			roots = append(roots, t)
		} else {
			children[*t.ParentID] = append(children[*t.ParentID], t)
		}
	}
	byOrder := func(ts []Task) {
		sort.Slice(ts, func(i, j int) bool {
			if ts[i].SortOrder != ts[j].SortOrder {
				return ts[i].SortOrder < ts[j].SortOrder
			}
			return ts[i].ID < ts[j].ID
		})
	}
	byOrder(roots)
	for _, kids := range children {
		byOrder(kids)
	}

	type window struct{ s, f string }
	eff := map[string]window{}
	derived := map[string]bool{}
	hasDate := map[string]bool{} // task itself carries a date/milestone
	subHas := map[string]bool{}  // task or any descendant carries a date/milestone

	// Pass 1 (post-order): effective windows + subtree inclusion.
	var compute func(t Task) window
	compute = func(t Task) window {
		var w window
		if t.StartDate != nil {
			w.s = dateOnly(*t.StartDate)
		}
		if t.FinishDate != nil {
			w.f = dateOnly(*t.FinishDate)
		}
		if w.f == "" && t.DueDate != nil {
			w.f = dateOnly(*t.DueDate)
		}
		hasDate[t.ID] = w.s != "" || w.f != "" || t.IsGanttMilestone
		sub := hasDate[t.ID]
		for _, c := range children[t.ID] {
			cw := compute(c)
			if cw.s != "" && (w.s == "" || cw.s < w.s) {
				w.s = cw.s
				derived[t.ID] = true
			}
			if cw.f != "" && (w.f == "" || cw.f > w.f) {
				w.f = cw.f
				derived[t.ID] = true
			}
			sub = sub || subHas[c.ID]
		}
		eff[t.ID] = w
		subHas[t.ID] = sub
		return w
	}
	for _, r := range roots {
		compute(r)
	}

	// Pass 2 (pre-order): emit included branches in tree order.
	var emit func(t Task, depth int)
	emit = func(t Task, depth int) {
		if !subHas[t.ID] {
			return
		}
		w := eff[t.ID]
		var es, ef *string
		if w.s != "" {
			v := w.s
			es = &v
		}
		if w.f != "" {
			v := w.f
			ef = &v
		}
		var cc int
		for _, c := range children[t.ID] {
			if c.CompletedAt != nil {
				cc++
			}
		}
		gv.Rows = append(gv.Rows, GanttRow{
			Task: t, Depth: depth, HasChildren: len(children[t.ID]) > 0,
			EffectiveStart: es, EffectiveFinish: ef, Derived: derived[t.ID],
			ChildCount: len(children[t.ID]), CompletedChildCount: cc,
		})
		for _, c := range children[t.ID] {
			emit(c, depth+1)
		}
	}
	for _, r := range roots {
		emit(r, 0)
	}

	gv.Edges, err = s.ganttEdges()
	return gv, err
}

// tasksForGantt loads every non-deleted task in scope (whole tree —
// filtering happens during the walk).
func (s *Service) tasksForGantt(listID *string) ([]Task, error) {
	q := `SELECT ` + taskCols + ` FROM tasks t WHERE t.deleted_at IS NULL`
	args := []any{}
	if listID != nil {
		q += ` AND t.list_id=?`
		args = append(args, *listID)
	}
	rows, err := s.readQuery(s.ctx(), q+` ORDER BY t.sort_order, t.rowid`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Task{}
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ganttEdges returns dependency edges between non-deleted tasks.
func (s *Service) ganttEdges() ([]DepEdge, error) {
	rows, err := s.readQuery(s.ctx(), `
SELECT d.depends_on, d.task_id FROM task_deps d
JOIN tasks a ON a.id=d.depends_on AND a.deleted_at IS NULL AND d.deleted_at IS NULL
JOIN tasks b ON b.id=d.task_id AND b.deleted_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DepEdge{}
	for rows.Next() {
		var e DepEdge
		if err := rows.Scan(&e.From, &e.To); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// dateOnly trims a stored date value to 'YYYY-MM-DD'.
func dateOnly(v string) string {
	if len(v) >= 10 {
		return v[:10]
	}
	return v
}
