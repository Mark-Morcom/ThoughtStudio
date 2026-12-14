package tasks

import (
	"sort"
)

// ActivityEvent is one observed lifecycle moment for a task.
type ActivityEvent struct {
	Kind   string `json:"kind"`   // created | moved | completed | reopened | archived | unarchived | archive_pinned | archive_unpinned | deleted | restored
	Detail string `json:"detail"` // for 'moved': milestone id
	At     int64  `json:"at"`     // unix seconds
}

// ActivityRow is a task plus its observed history, in tree order.
// No dates are required — every live task appears.
type ActivityRow struct {
	Task          Task            `json:"task"`
	Depth         int             `json:"depth"`
	HasChildren   bool            `json:"hasChildren"`
	Events        []ActivityEvent `json:"events"`
	FocusSessions []FocusSession  `json:"focusSessions,omitempty"`
}

// Activity returns every non-deleted task with its event history so the
// timeline can render observed work (created → column moves → done)
// instead of planned dates. Events only exist from migration v6 onward;
// older tasks fall back to created_at/completed_at on the task itself.
func (s *Service) Activity(listID *string) ([]ActivityRow, error) {
	all, err := s.tasksForGantt(listID) // same loader: all live tasks, tree scope
	if err != nil {
		return nil, err
	}
	events, err := s.allTaskEvents()
	if err != nil {
		return nil, err
	}
	sessions, err := s.focusSessions()
	if err != nil {
		return nil, err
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

	out := []ActivityRow{}
	var emit func(t Task, depth int)
	emit = func(t Task, depth int) {
		ev := events[t.ID]
		// Seed creation from the task row when no event log exists yet,
		// so pre-v6 history still has a start point.
		if len(ev) == 0 || ev[0].Kind != "created" {
			ev = append([]ActivityEvent{{Kind: "created", At: t.CreatedAt}}, ev...)
		}
		if t.CompletedAt != nil {
			last := ev[len(ev)-1]
			if last.Kind != "completed" {
				ev = append(ev, ActivityEvent{Kind: "completed", At: *t.CompletedAt})
			}
		}
		out = append(out, ActivityRow{
			Task: t, Depth: depth, HasChildren: len(children[t.ID]) > 0, Events: ev, FocusSessions: sessions[t.ID],
		})
		for _, c := range children[t.ID] {
			emit(c, depth+1)
		}
	}
	for _, r := range roots {
		emit(r, 0)
	}
	return out, nil
}

// allTaskEvents loads the whole event log grouped by task.
func (s *Service) allTaskEvents() (map[string][]ActivityEvent, error) {
	rows, err := s.readQuery(s.ctx(),
		`SELECT task_id, kind, detail, at FROM task_events ORDER BY task_id, at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]ActivityEvent{}
	for rows.Next() {
		var id string
		var e ActivityEvent
		if err := rows.Scan(&id, &e.Kind, &e.Detail, &e.At); err != nil {
			return nil, err
		}
		out[id] = append(out[id], e)
	}
	return out, rows.Err()
}
