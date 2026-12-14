package tasks

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"thoughtcompass/internal/db"
)

// Service is the single entry point for all task/list operations.
// All hierarchy-mutating work happens inside a transaction here, never in
// the frontend.
type Service struct {
	db            *db.DB
	environmentID string
	scopeRevision *int64
}

func NewService(d *db.DB) *Service { return &Service{db: d} }

func (s *Service) ctx() context.Context { return context.Background() }

// ---------------------------------------------------------------- lists

func (s *Service) Lists() ([]List, error) {
	rows, err := s.readQuery(s.ctx(), `
SELECT l.id, l.name, l.description, l.sort_order, l.created_at, l.updated_at,
       (SELECT COUNT(*) FROM tasks t WHERE t.list_id=l.id AND t.deleted_at IS NULL
          AND t.completed_at IS NULL) AS outstanding
FROM lists l WHERE l.deleted_at IS NULL ORDER BY l.sort_order, l.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []List{}
	for rows.Next() {
		var l List
		if err := rows.Scan(&l.ID, &l.Name, &l.Description, &l.SortOrder,
			&l.CreatedAt, &l.UpdatedAt, &l.Outstanding); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Service) CreateList(name, description string) (List, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return List{}, errors.New("list name is required")
	}
	var l List
	err := s.db.Tx(s.ctx(), func(tx *sql.Tx) error {
		l.ID = db.NewUUID()
		if _, err := tx.ExecContext(s.ctx(), `
INSERT INTO lists(id, name, description, sort_order, created_at, updated_at)
VALUES(?, ?, ?, COALESCE((SELECT MAX(sort_order)+1 FROM lists WHERE deleted_at IS NULL),0), ?, ?)`,
			l.ID, name, description, now(), now()); err != nil {
			return err
		}
		if s.environmentID != "" {
			if _, err := tx.ExecContext(s.ctx(), `INSERT IGNORE INTO workspace_lists(workspace_id,list_id) VALUES(?,?)`, s.environmentID, l.ID); err != nil {
				return err
			}
		}
		return tx.QueryRowContext(s.ctx(),
			`SELECT id,name,description,sort_order,created_at,updated_at FROM lists WHERE id=?`, l.ID).
			Scan(&l.ID, &l.Name, &l.Description, &l.SortOrder, &l.CreatedAt, &l.UpdatedAt)
	})
	return l, err
}

func (s *Service) RenameList(id string, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("list name is required")
	}
	res, err := s.db.DB().ExecContext(s.ctx(),
		`UPDATE lists SET name=?, updated_at=? WHERE id=? AND deleted_at IS NULL`, name, now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Service) UpdateListDescription(id string, description string) error {
	res, err := s.db.DB().ExecContext(s.ctx(),
		`UPDATE lists SET description=?, updated_at=? WHERE id=? AND deleted_at IS NULL`, description, now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteList soft-deletes a list and all its tasks.
func (s *Service) DeleteList(id string) error {
	return s.db.Tx(s.ctx(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(s.ctx(),
			`UPDATE lists SET deleted_at=? WHERE id=? AND deleted_at IS NULL`, now(), id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		_, err = tx.ExecContext(s.ctx(),
			`UPDATE tasks SET deleted_at=?, updated_at=? WHERE list_id=? AND deleted_at IS NULL`,
			now(), now(), id)
		return err
	})
}

// ReorderLists persists a new sidebar ordering. ids must be the full set of
// active list ids.
func (s *Service) ReorderLists(ids []string) error {
	return s.db.Tx(s.ctx(), func(tx *sql.Tx) error {
		for i, id := range ids {
			if _, err := tx.ExecContext(s.ctx(),
				`UPDATE lists SET sort_order=?, updated_at=? WHERE id=? AND deleted_at IS NULL`,
				i, now(), id); err != nil {
				return err
			}
		}
		return nil
	})
}

// ---------------------------------------------------------------- tasks: reads

func (s *Service) taskByID(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id string) (Task, error) {
	t, err := scanTask(q.QueryRowContext(ctx,
		`SELECT `+taskCols+` FROM tasks t WHERE t.id=? AND t.deleted_at IS NULL`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, err
}

func (s *Service) GetTask(id string) (Task, error) {
	return s.taskByID(s.ctx(), s.db.DB(), id)
}

// TasksIn returns active tasks for a list under parentID (nil = top level).
func (s *Service) TasksIn(listID string, parentID *string) ([]Task, error) {
	var rows *sql.Rows
	var err error
	base := `SELECT ` + taskCols + `,
	(SELECT COUNT(*) FROM tasks c WHERE c.parent_id=t.id AND c.deleted_at IS NULL) ,
	(SELECT COUNT(*) FROM tasks c WHERE c.parent_id=t.id AND c.deleted_at IS NULL AND c.completed_at IS NOT NULL)
	FROM tasks t WHERE t.list_id=? AND t.deleted_at IS NULL AND t.completed_at IS NULL`
	if parentID == nil {
		rows, err = s.readQuery(s.ctx(), base+` AND t.parent_id IS NULL ORDER BY t.sort_order, t.rowid`, listID)
	} else {
		rows, err = s.readQuery(s.ctx(), base+` AND t.parent_id=? ORDER BY t.sort_order, t.rowid`, listID, *parentID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Task{}
	for rows.Next() {
		t, err := scanTaskAgg(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// AllTasks returns every active task across all lists (flat; frontend builds
// trees per list).
func (s *Service) AllTasks() ([]Task, error) {
	rows, err := s.readQuery(s.ctx(), `
SELECT `+taskCols+` FROM tasks t
WHERE t.deleted_at IS NULL AND t.completed_at IS NULL
ORDER BY t.list_id, t.sort_order, t.rowid`)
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

func (s *Service) Detail(id string) (TaskDetail, error) {
	var d TaskDetail
	var err error
	s.Opened(id) // continuity: record that this task was viewed
	d.Task, err = s.taskByID(s.ctx(), s.db.DB(), id)
	if err != nil {
		return d, err
	}
	if err := s.readRow(s.ctx(),
		`SELECT name FROM lists WHERE id=?`, d.Task.ListID).Scan(&d.ListName); err != nil {
		return d, err
	}
	ancs, err := ancestorIDs(s.ctx(), s.db.DB(), id)
	if err != nil {
		return d, err
	}
	// ancs is parent->root; breadcrumb wants root->parent.
	for i := len(ancs) - 1; i >= 0; i-- {
		t, err := s.taskByID(s.ctx(), s.db.DB(), ancs[i])
		if err != nil {
			return d, err
		}
		d.Breadcrumb = append(d.Breadcrumb, t)
	}
	// children: split by completion
	rows, err := s.readQuery(s.ctx(),
		`SELECT `+taskCols+` FROM tasks t WHERE t.parent_id=? AND t.deleted_at IS NULL
		 ORDER BY t.sort_order, t.rowid`, id)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return d, err
		}
		if t.CompletedAt != nil {
			d.Completed = append(d.Completed, t)
		} else {
			d.Children = append(d.Children, t)
		}
	}
	if err := rows.Err(); err != nil {
		return d, err
	}
	if d.DependsOn, err = s.Dependencies(id); err != nil {
		return d, err
	}
	for _, dep := range d.DependsOn {
		if dep.CompletedAt == nil {
			d.Blocked = true
			break
		}
	}
	return d, nil
}

// DueFilter selects active tasks due today or overdue (date-only compare,
// local timezone applied by caller-provided "today" string).
func (s *Service) DueOnOrBefore(today string, overdueOnly bool) ([]Task, error) {
	op := "<="
	if overdueOnly {
		op = "<"
	}
	rows, err := s.readQuery(s.ctx(), `
SELECT `+taskCols+` FROM tasks t
WHERE t.deleted_at IS NULL AND t.completed_at IS NULL AND t.due_date IS NOT NULL
  AND date(t.due_date) `+op+` ?
ORDER BY t.due_date, t.sort_order`, today)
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

// Search matches title/description across all hierarchy levels, active and
// completed, and returns breadcrumb paths.
func (s *Service) Search(query string) ([]SearchResult, error) {
	q := "%" + strings.ToLower(strings.TrimSpace(query)) + "%"
	if q == "%%" {
		return []SearchResult{}, nil
	}
	rows, err := s.readQuery(s.ctx(), `
SELECT `+taskCols+`, l.name FROM tasks t JOIN lists l ON l.id=t.list_id
WHERE t.deleted_at IS NULL AND l.deleted_at IS NULL
  AND (LOWER(t.title) LIKE ? OR LOWER(t.description) LIKE ?)
ORDER BY t.completed_at IS NOT NULL, t.updated_at DESC LIMIT 200`, q, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hits []struct {
		t Task
		l string
	}
	for rows.Next() {
		var t Task
		var parent sql.NullString
		var completed, lastOpened, archived sql.NullInt64
		var due, start, finish sql.NullString
		var focus, milestone, pinned int
		var lname string
		if err := rows.Scan(&t.ID, &t.ListID, &parent, &t.Title, &t.Description, &due,
			&t.Priority, &t.SortOrder, &completed, &t.CreatedAt, &t.UpdatedAt,
			&focus, &lastOpened, &t.MilestoneID, &start, &finish, &milestone,
			&archived, &pinned, &lname); err != nil {
			return nil, err
		}
		t.ParentID, t.DueDate, t.CompletedAt = nsStr(parent), nsStr(due), ns(completed)
		t.StartDate, t.FinishDate = nsStr(start), nsStr(finish)
		t.LastOpenedAt = ns(lastOpened)
		t.ArchivedAt = ns(archived)
		t.ArchivePinned = pinned != 0
		t.IsFocus = focus != 0
		t.IsGanttMilestone = milestone != 0
		hits = append(hits, struct {
			t Task
			l string
		}{t, lname})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Build breadcrumbs without per-hit queries: one pass for the parent
	// map, one chunked IN() load for every ancestor row involved.
	prows, err := s.readQuery(s.ctx(), `SELECT id, parent_id FROM tasks`)
	if err != nil {
		return nil, err
	}
	parentOf := map[string]string{}
	for prows.Next() {
		var id string
		var p sql.NullString
		if err := prows.Scan(&id, &p); err != nil {
			prows.Close()
			return nil, err
		}
		if p.Valid {
			parentOf[id] = p.String
		}
	}
	if err := prows.Err(); err != nil {
		prows.Close()
		return nil, err
	}
	prows.Close()

	chains := make(map[string][]string, len(hits))
	need := map[string]bool{}
	for _, h := range hits {
		seen := map[string]bool{h.t.ID: true}
		for pid := h.t.ParentID; pid != nil && *pid != ""; {
			aid := *pid
			if seen[aid] {
				break
			}
			seen[aid] = true
			chains[h.t.ID] = append(chains[h.t.ID], aid) // parent -> root
			need[aid] = true
			next, ok := parentOf[aid]
			if !ok {
				break
			}
			pid = &next
		}
	}

	byID := map[string]Task{}
	ids := make([]string, 0, len(need))
	for id := range need {
		ids = append(ids, id)
	}
	for i := 0; i < len(ids); i += 500 {
		chunk := ids[i:min(i+500, len(ids))]
		ph := "?" + strings.Repeat(",?", len(chunk)-1)
		args := make([]any, len(chunk))
		for j, id := range chunk {
			args[j] = id
		}
		arows, err := s.readQuery(s.ctx(),
			`SELECT `+taskCols+` FROM tasks t WHERE t.deleted_at IS NULL AND t.id IN (`+ph+`)`, args...)
		if err != nil {
			return nil, err
		}
		for arows.Next() {
			t, err := scanTask(arows)
			if err != nil {
				arows.Close()
				return nil, err
			}
			byID[t.ID] = t
		}
		if err := arows.Err(); err != nil {
			arows.Close()
			return nil, err
		}
		arows.Close()
	}

	out := []SearchResult{}
	for _, h := range hits {
		r := SearchResult{Task: h.t, ListName: h.l}
		chain := chains[h.t.ID]
		for i := len(chain) - 1; i >= 0; i-- {
			if t, ok := byID[chain[i]]; ok {
				r.Breadcrumb = append(r.Breadcrumb, t)
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// ---------------------------------------------------------------- tasks: writes

// CreateTask inserts a task at the end of its siblings. If parentID points to
// a completed task, the parent chain is reopened (spec rule 6).
func (s *Service) CreateTask(listID string, parentID *string, title string) (Task, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return Task{}, ErrTitleRequired
	}
	title, parsedDue := ParseTitle(title)
	var t Task
	err := s.db.Tx(s.ctx(), func(tx *sql.Tx) error {
		if err := s.checkScopeCreation(tx, listID, parentID); err != nil {
			return err
		}
		var siblingScope string
		var args []any
		if parentID == nil {
			siblingScope = `parent_id IS NULL AND list_id=?`
			args = []any{listID}
		} else {
			// Parent must exist, be active, and share the list.
			p, err := s.taskByID(s.ctx(), tx, *parentID)
			if err != nil {
				return err
			}
			if p.ListID != listID {
				return errors.New("parent belongs to a different list")
			}
			siblingScope = `parent_id=?`
			args = []any{*parentID}
		}
		// New tasks land in the first milestone column. With UUID identity
		// there is no schema-level constant default the way integer id 1
		// used to provide, so resolve it here.
		firstMilestone, err := s.firstMilestoneID(s.ctx(), tx)
		if err != nil {
			return err
		}
		t.ID = db.NewUUID()
		if _, err := tx.ExecContext(s.ctx(), `
INSERT INTO tasks(id, list_id, parent_id, title, due_date, sort_order, created_at, updated_at, milestone_id)
VALUES(?, ?, ?, ?, ?, COALESCE((SELECT MAX(sort_order)+1 FROM tasks WHERE `+siblingScope+
			` AND deleted_at IS NULL),0), ?, ?, ?)`,
			append([]any{t.ID, listID, nstr(parentID), title, parsedDue}, append(args, now(), now(), firstMilestone)...)...); err != nil {
			return err
		}
		if err := logEventTx(s.ctx(), tx, t.ID, "created", ""); err != nil {
			return err
		}
		// Rule 6: reopen completed ancestors of the new task.
		if parentID != nil {
			ancs, err := ancestorIDs(s.ctx(), tx, t.ID)
			if err != nil {
				return err
			}
			var toReopen []string
			for _, a := range ancs {
				var c sql.NullInt64
				if err := tx.QueryRowContext(s.ctx(), `SELECT completed_at FROM tasks WHERE id=?`, a).Scan(&c); err != nil {
					return err
				}
				if c.Valid {
					toReopen = append(toReopen, a)
				}
			}
			if err := reopenTx(s.ctx(), tx, toReopen); err != nil {
				return err
			}
			if err := s.resetMilestonesTx(s.ctx(), tx, toReopen); err != nil {
				return err
			}
		}
		if parentID != nil {
			if err := s.propagateMilestoneTx(s.ctx(), tx, t.ID); err != nil {
				return err
			}
		}
		var err2 error
		t, err2 = s.taskByID(s.ctx(), tx, t.ID)
		return err2
	})
	return t, err
}

func (s *Service) UpdateTask(id string, title, description string, dueDate *string, priority Priority) error {
	title = strings.TrimSpace(title)
	if title == "" {
		return ErrTitleRequired
	}
	if priority < PriorityLow || priority > PriorityHigh {
		return errors.New("invalid priority")
	}
	if dueDate != nil {
		d := strings.TrimSpace(*dueDate)
		if d == "" {
			dueDate = nil
		} else if parsed := ParseDue(d); parsed != nil {
			dueDate = parsed
		} else {
			return fmt.Errorf("unrecognised due date %q (try YYYY-MM-DD or e.g. 'next friday at 6pm')", d)
		}
	}
	res, err := s.db.DB().ExecContext(s.ctx(),
		`UPDATE tasks SET title=?, description=?, due_date=?, priority=?, updated_at=?
		 WHERE id=? AND deleted_at IS NULL`,
		title, description, dueDate, int(priority), now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// CompleteTask completes a leaf or a task whose children are all complete,
// then cascades completion up through eligible ancestors (rules 1–4).
func (s *Service) CompleteTask(id string) error {
	return s.db.Tx(s.ctx(), func(tx *sql.Tx) error {
		return s.completeTx(s.ctx(), tx, id)
	})
}

// completeTx completes a task inside an existing transaction. Also moves it
// (and any cascade-completed ancestors) to the Done milestone so Kanban
// boards stay consistent with the completion engine.
func (s *Service) completeTx(ctx context.Context, tx *sql.Tx, id string) error {
	t, err := s.taskByID(ctx, tx, id)
	if err != nil {
		return err
	}
	if t.CompletedAt != nil {
		return nil // idempotent
	}
	var open int64
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM tasks WHERE parent_id=? AND deleted_at IS NULL AND completed_at IS NULL`,
		id).Scan(&open); err != nil {
		return err
	}
	if open > 0 {
		return ErrHasOpenChildren
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE tasks SET completed_at=?, updated_at=? WHERE id=?`, now(), now(), id); err != nil {
		return err
	}
	if err := logEventTx(ctx, tx, id, "completed", ""); err != nil {
		return err
	}
	done, err := s.doneMilestoneID(ctx, tx)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tasks SET milestone_id=? WHERE id=?`, done, id); err != nil {
		return err
	}
	return cascadeCompleteTx(ctx, tx, id, done)
}

// ReopenTask reopens a completed task and clears completion on every
// completed ancestor (rule 5).
func (s *Service) ReopenTask(id string) error {
	return s.db.Tx(s.ctx(), func(tx *sql.Tx) error {
		t, err := s.taskByID(s.ctx(), tx, id)
		if err != nil {
			return err
		}
		if t.CompletedAt == nil {
			return nil
		}
		if _, err := tx.ExecContext(s.ctx(),
			`UPDATE tasks SET completed_at=NULL, archived_at=NULL, archive_pinned=0, updated_at=? WHERE id=?`, now(), id); err != nil {
			return err
		}
		if err := logEventTx(s.ctx(), tx, id, "reopened", ""); err != nil {
			return err
		}
		ancs, err := ancestorIDs(s.ctx(), tx, id)
		if err != nil {
			return err
		}
		var toReopen []string
		for _, a := range ancs {
			var c sql.NullInt64
			if err := tx.QueryRowContext(s.ctx(), `SELECT completed_at FROM tasks WHERE id=?`, a).Scan(&c); err != nil {
				return err
			}
			if c.Valid {
				toReopen = append(toReopen, a)
			}
		}
		if err := reopenTx(s.ctx(), tx, toReopen); err != nil {
			return err
		}
		// Reopened tasks leave Done — back to the first milestone.
		return s.resetMilestonesTx(s.ctx(), tx, append(toReopen, id))
	})
}

// DeleteTask soft-deletes a task and its whole subtree. Completing ancestors
// afterwards is safe: a deleted child no longer counts as incomplete.
func (s *Service) DeleteTask(id string) error {
	return s.db.Tx(s.ctx(), func(tx *sql.Tx) error {
		if _, err := s.taskByID(s.ctx(), tx, id); err != nil {
			return err
		}
		ids, err := descendantIDs(s.ctx(), tx, id)
		if err != nil {
			return err
		}
		ids = append([]string{id}, ids...)
		// Open focus sessions on deleted tasks (or their descendants) end
		// here — never orphaned rows claiming attention that no longer exists.
		for _, tid := range ids {
			if _, err := tx.ExecContext(s.ctx(), `UPDATE focus_sessions SET ended_at=? WHERE task_id=? AND ended_at=0`, now(), tid); err != nil {
				return err
			}
		}
		for _, tid := range ids {
			if _, err := tx.ExecContext(s.ctx(),
				`UPDATE tasks SET deleted_at=?, updated_at=? WHERE id=?`, now(), now(), tid); err != nil {
				return err
			}
			if err := logEventTx(s.ctx(), tx, tid, "deleted", ""); err != nil {
				return err
			}
		}
		// Ancestors' derived milestones may need recomputing now that this
		// subtree no longer counts.
		return s.propagateMilestoneTx(s.ctx(), tx, id)
	})
}

// MoveTask re-parents a task (possibly across lists) and inserts it at index
// among its new siblings. Descendants move with it; if the list changes the
// whole subtree is re-assigned. Circular moves are rejected. If the new
// parent is completed, its chain reopens; the moved task's old ancestors are
// re-evaluated for completion.
func (s *Service) MoveTask(id string, targetListID string, targetParentID *string, index int) error {
	return s.db.Tx(s.ctx(), func(tx *sql.Tx) error {
		if _, err := s.taskByID(s.ctx(), tx, id); err != nil {
			return err
		}
		if targetParentID != nil && *targetParentID == id {
			return ErrCircular
		}
		// Verify target list exists.
		var ln int64
		if err := tx.QueryRowContext(s.ctx(),
			`SELECT COUNT(*) FROM lists WHERE id=? AND deleted_at IS NULL`, targetListID).Scan(&ln); err != nil {
			return err
		}
		if ln == 0 {
			return ErrNotFound
		}
		if targetParentID != nil {
			p, err := s.taskByID(s.ctx(), tx, *targetParentID)
			if err != nil {
				return err
			}
			if p.ListID != targetListID {
				return errors.New("target parent belongs to a different list")
			}
			// Reject cycles: id must not be an ancestor of targetParent.
			ancs, err := ancestorIDs(s.ctx(), tx, *targetParentID)
			if err != nil {
				return err
			}
			for _, a := range ancs {
				if a == id {
					return ErrCircular
				}
			}
		}
		oldAncestors, err := ancestorIDs(s.ctx(), tx, id)
		if err != nil {
			return err
		}

		// Reparent. Compact siblings by placing at index via renumbering.
		if _, err := tx.ExecContext(s.ctx(),
			`UPDATE tasks SET parent_id=?, list_id=?, updated_at=? WHERE id=?`,
			nstr(targetParentID), targetListID, now(), id); err != nil {
			return err
		}
		// Subtree list consistency.
		desc, err := descendantIDs(s.ctx(), tx, id)
		if err != nil {
			return err
		}
		for _, d := range desc {
			if _, err := tx.ExecContext(s.ctx(),
				`UPDATE tasks SET list_id=?, updated_at=? WHERE id=?`, targetListID, now(), d); err != nil {
				return err
			}
		}
		if err := insertAtTx(s.ctx(), tx, targetListID, targetParentID, id, index); err != nil {
			return err
		}

		// New parent completed? Reopen its chain (moved task may be active).
		if targetParentID != nil {
			if tc, _ := s.taskByID(s.ctx(), tx, id); tc.CompletedAt == nil {
				ancs, err := ancestorIDs(s.ctx(), tx, id)
				if err != nil {
					return err
				}
				var toReopen []string
				for _, a := range ancs {
					var c sql.NullInt64
					if err := tx.QueryRowContext(s.ctx(), `SELECT completed_at FROM tasks WHERE id=?`, a).Scan(&c); err != nil {
						return err
					}
					if c.Valid {
						toReopen = append(toReopen, a)
					}
				}
				if err := reopenTx(s.ctx(), tx, toReopen); err != nil {
					return err
				}
				if err := s.resetMilestonesTx(s.ctx(), tx, toReopen); err != nil {
					return err
				}
			}
		}
		// Old ancestors may now be fully complete (their child left).
		doneMs, err := s.doneMilestoneID(s.ctx(), tx)
		if err != nil {
			return err
		}
		for _, a := range oldAncestors {
			var open int64
			if err := tx.QueryRowContext(s.ctx(),
				`SELECT COUNT(*) FROM tasks WHERE parent_id=? AND deleted_at IS NULL AND completed_at IS NULL`,
				a).Scan(&open); err != nil {
				return err
			}
			if open == 0 {
				if _, err := tx.ExecContext(s.ctx(),
					`UPDATE tasks SET completed_at=?, milestone_id=?, updated_at=? WHERE id=? AND completed_at IS NULL`,
					now(), doneMs, now(), a); err != nil {
					return err
				}
			} else {
				break
			}
		}
		// The new parent's derived column must reflect the arrived child.
		return s.propagateMilestoneTx(s.ctx(), tx, id)
	})
}

// ReorderTasks persists a manual ordering for the children of parentID
// (nil = top level of listID). ids must be the full current sibling set.
func (s *Service) ReorderTasks(listID string, parentID *string, ids []string) error {
	return s.db.Tx(s.ctx(), func(tx *sql.Tx) error {
		for i, id := range ids {
			var res sql.Result
			var err error
			if parentID == nil {
				res, err = tx.ExecContext(s.ctx(),
					`UPDATE tasks SET sort_order=?, updated_at=? WHERE id=? AND list_id=? AND parent_id IS NULL AND deleted_at IS NULL`,
					i, now(), id, listID)
			} else {
				res, err = tx.ExecContext(s.ctx(),
					`UPDATE tasks SET sort_order=?, updated_at=? WHERE id=? AND list_id=? AND parent_id=? AND deleted_at IS NULL`,
					i, now(), id, listID, *parentID)
			}
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return fmt.Errorf("task %s is not a sibling in this scope", id)
			}
		}
		return nil
	})
}

// insertAtTx renumbers the sibling scope so task id sits at index.
func insertAtTx(ctx context.Context, tx *sql.Tx, listID string, parentID *string, id string, index int) error {
	var rows *sql.Rows
	var err error
	if parentID == nil {
		rows, err = tx.QueryContext(ctx,
			`SELECT id FROM tasks WHERE list_id=? AND parent_id IS NULL AND deleted_at IS NULL ORDER BY sort_order, rowid`, listID)
	} else {
		rows, err = tx.QueryContext(ctx,
			`SELECT id FROM tasks WHERE list_id=? AND parent_id=? AND deleted_at IS NULL ORDER BY sort_order, rowid`, listID, *parentID)
	}
	if err != nil {
		return err
	}
	var sibs []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			rows.Close()
			return err
		}
		sibs = append(sibs, s)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	// Remove id, then insert at clamped index.
	out := sibs[:0]
	for _, s := range sibs {
		if s != id {
			out = append(out, s)
		}
	}
	if index < 0 {
		index = 0
	}
	if index > len(out) {
		index = len(out)
	}
	out = append(out[:index], append([]string{id}, out[index:]...)...)
	for i, s := range out {
		if _, err := tx.ExecContext(ctx,
			`UPDATE tasks SET sort_order=?, updated_at=? WHERE id=?`, i, now(), s); err != nil {
			return err
		}
	}
	return nil
}

// Today returns "today" in local time as YYYY-MM-DD for the frontend's use.
func (s *Service) Today() string {
	return time.Now().Format("2006-01-02")
}
