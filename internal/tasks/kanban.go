package tasks

import (
	"thoughtcompass/internal/db"
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Board scopes: combined (listID nil, parentID nil) shows root tasks across
// all lists; list board (listID set) shows that list's roots; parent board
// (parentID set) shows that task's direct children.
func (s *Service) Board(listID, parentID *string) ([]Milestone, error) {
	ms, err := s.Milestones()
	if err != nil {
		return nil, err
	}
	var where string
	var args []any
	switch {
	case parentID != nil:
		where = `t.parent_id=?`
		args = []any{*parentID}
	case listID != nil:
		where = `t.list_id=? AND t.parent_id IS NULL`
		args = []any{*listID}
	default:
		where = `t.parent_id IS NULL`
	}
	// Archived completed work leaves the board; recent completions stay in
	// Done for the retention window (see archive.go).
	retention := s.archiveRetentionHours()
	arch, archArgs := s.archiveClause("t")
	where += ` AND NOT (` + arch + `)`
	args = append(args, archArgs...)
	rows, err := s.readQuery(s.ctx(),
		`SELECT `+taskCols+`,
		(SELECT COUNT(*) FROM tasks c WHERE c.parent_id=t.id AND c.deleted_at IS NULL),
		(SELECT COUNT(*) FROM tasks c WHERE c.parent_id=t.id AND c.deleted_at IS NULL AND c.completed_at IS NOT NULL)
		FROM tasks t
		 WHERE t.deleted_at IS NULL AND `+where+`
		 ORDER BY t.milestone_id, t.sort_order, t.rowid`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byMs := map[string][]Task{}
	for rows.Next() {
		t, err := scanTaskAgg(rows)
		if err != nil {
			return nil, err
		}
		s.archiveAt(&t, retention)
		byMs[t.MilestoneID] = append(byMs[t.MilestoneID], t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range ms {
		ms[i].Tasks = byMs[ms[i].ID]
	}
	return s.attachChildTitles(s.ctx(), s.db.DB(), ms)
}

// attachChildTitles fills ChildTitles on cards that have children, so the
// frontend can show a compact subtask list without N+1 calls.
func (s *Service) attachChildTitles(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, ms []Milestone) ([]Milestone, error) {
	var ids []string
	for i := range ms {
		for _, t := range ms[i].Tasks {
			if t.ChildCount > 0 {
				ids = append(ids, t.ID)
			}
		}
	}
	if len(ids) == 0 {
		return ms, nil
	}
	placeholders := strings.Repeat("?,", len(ids)-1) + "?"
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := q.QueryContext(ctx,
		`SELECT parent_id, title FROM tasks
		 WHERE parent_id IN (`+placeholders+`) AND deleted_at IS NULL
		 ORDER BY sort_order, rowid`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	titles := map[string][]string{}
	for rows.Next() {
		var pid string
		var title string
		if err := rows.Scan(&pid, &title); err != nil {
			return nil, err
		}
		titles[pid] = append(titles[pid], title)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range ms {
		for j := range ms[i].Tasks {
			if c := titles[ms[i].Tasks[j].ID]; c != nil {
				ms[i].Tasks[j].ChildTitles = c
			}
		}
	}
	return ms, nil
}

// Milestones lists workflow columns in order.
func (s *Service) Milestones() ([]Milestone, error) {
	rows, err := s.readQuery(s.ctx(),
		`SELECT id, name, sort_order, is_done, is_wip, is_recorded FROM milestones WHERE deleted_at IS NULL ORDER BY sort_order, rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Milestone{}
	for rows.Next() {
		var m Milestone
		var done, wip, rec int
		if err := rows.Scan(&m.ID, &m.Name, &m.SortOrder, &done, &wip, &rec); err != nil {
			return nil, err
		}
		m.IsDone, m.IsWip, m.IsRecorded = done != 0, wip != 0, rec != 0
		out = append(out, m)
	}
	return out, rows.Err()
}

// SetMilestone moves a task to a workflow column. Done columns go through
// the real completion engine (so open children block the move); dragging a
// completed task out of Done reopens it per the existing rules.
func (s *Service) SetMilestone(id, milestoneID string) error {
	return s.db.Tx(s.ctx(), func(tx *sql.Tx) error {
		m, err := s.milestoneByID(s.ctx(), tx, milestoneID)
		if err != nil {
			return err
		}
		t, err := s.taskByID(s.ctx(), tx, id)
		if err != nil {
			return err
		}
		if m.IsDone {
			if t.CompletedAt == nil {
				if err := s.completeTx(s.ctx(), tx, id); err != nil {
					return err
				}
			}
			_, err := tx.ExecContext(s.ctx(), `UPDATE tasks SET milestone_id=? WHERE id=?`, milestoneID, id)
			return err
		}
		if t.CompletedAt != nil {
			// Reopen through the standard engine first (clears ancestors
			// and resets their milestones), then land on the target column.
			ancs, err := ancestorIDs(s.ctx(), tx, id)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(s.ctx(),
				`UPDATE tasks SET completed_at=NULL, archived_at=NULL, archive_pinned=0, updated_at=? WHERE id=?`, now(), id); err != nil {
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
		_, err = tx.ExecContext(s.ctx(),
			`UPDATE tasks SET milestone_id=?, updated_at=? WHERE id=?`, milestoneID, now(), id)
		if err != nil {
			return err
		}
		if err := logEventTx(s.ctx(), tx, id, "moved", milestoneID); err != nil {
			return err
		}
		return s.propagateMilestoneTx(s.ctx(), tx, id)
	})
}

// propagateMilestoneTx derives each ancestor's column from its children:
// a parent shows the column of its most-advanced incomplete child, or the
// first column when every incomplete child is still at the start. Completed
// children are ignored — the completion engine owns the done state.
func (s *Service) propagateMilestoneTx(ctx context.Context, tx *sql.Tx, id string) error {
	ancs, err := ancestorIDs(ctx, tx, id)
	if err != nil {
		return err
	}
	for _, a := range ancs {
		// Already-completed ancestors are handled by the completion engine.
		var done sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT completed_at FROM tasks WHERE id=?`, a).Scan(&done); err != nil {
			return err
		}
		if done.Valid {
			continue
		}
		var target sql.NullString
		if err := tx.QueryRowContext(ctx, `
SELECT m.id FROM tasks t JOIN milestones m ON m.id=t.milestone_id
WHERE t.parent_id=? AND t.deleted_at IS NULL AND t.completed_at IS NULL AND m.deleted_at IS NULL
ORDER BY m.sort_order DESC, m.id DESC LIMIT 1`, a).Scan(&target); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if target.Valid {
			if _, err := tx.ExecContext(ctx, `UPDATE tasks SET milestone_id=? WHERE id=?`, target.String, a); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) CreateMilestone(name string, recorded bool) (Milestone, error) {
	var m Milestone
	name = strings.TrimSpace(name)
	if name == "" {
		return m, ErrTitleRequired
	}
	rec := 0
	if recorded {
		rec = 1
	}
	m.ID = db.NewUUID()
	if _, err := s.db.DB().ExecContext(s.ctx(), `
INSERT INTO milestones(id, name, sort_order, is_recorded)
VALUES(?, ?, COALESCE((SELECT MAX(sort_order)+1 FROM milestones),0), ?)`, m.ID, name, rec); err != nil {
		return m, err
	}
	m.Name = name
	ms, err := s.Milestones()
	if err != nil {
		return m, err
	}
	for _, x := range ms {
		if x.ID == m.ID {
			return x, nil
		}
	}
	return m, nil
}

// SetMilestoneRecorded toggles whether time spent in a column counts as
// active work in the activity timeline.
func (s *Service) SetMilestoneRecorded(id string, recorded bool) error {
	// Recording is meaningless in the done column — completed work accrues nothing.
	rec := 0
	if recorded {
		rec = 1
	}
	_, err := s.db.DB().ExecContext(s.ctx(), `UPDATE milestones SET is_recorded=? WHERE id=? AND (?=0 OR is_done=0)`, rec, id, rec)
	return err
}

func (s *Service) RenameMilestone(id string, name string) error {
	if strings.TrimSpace(name) == "" {
		return ErrTitleRequired
	}
	res, err := s.db.DB().ExecContext(s.ctx(), `UPDATE milestones SET name=? WHERE id=?`, name, id)
	if err != nil {
		return err
	}
	return ensureAffected(res)
}

func (s *Service) ReorderMilestones(ids []string) error {
	return s.db.Tx(s.ctx(), func(tx *sql.Tx) error {
		for i, id := range ids {
			if _, err := tx.ExecContext(s.ctx(),
				`UPDATE milestones SET sort_order=? WHERE id=?`, i, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// DeleteMilestone removes a column; its tasks are merged into the first
// remaining column. Completion state is preserved — a completed task moved
// out of a deleted Done column stays completed.
func (s *Service) DeleteMilestone(id string) error {
	return s.db.Tx(s.ctx(), func(tx *sql.Tx) error {
		if _, err := s.milestoneByID(s.ctx(), tx, id); err != nil {
			return err
		}
		var count int
		if err := tx.QueryRowContext(s.ctx(), `SELECT COUNT(*) FROM milestones WHERE deleted_at IS NULL`).Scan(&count); err != nil {
			return err
		}
		if count <= 1 {
			return errors.New("cannot delete the last milestone")
		}
		var target string
		if err := tx.QueryRowContext(s.ctx(),
			`SELECT id FROM milestones WHERE id<>? AND deleted_at IS NULL ORDER BY sort_order, id LIMIT 1`, id).Scan(&target); err != nil {
			return err
		}
		if _, err := tx.ExecContext(s.ctx(),
			`UPDATE tasks SET milestone_id=? WHERE milestone_id=?`, target, id); err != nil {
			return err
		}
		// If the deleted column carried the wip flag, pass it to the merge target.
		if _, err := tx.ExecContext(s.ctx(),
			`UPDATE milestones SET is_wip=1 WHERE id=? AND (SELECT is_wip FROM milestones WHERE id=?)=1`,
			target, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(s.ctx(), `UPDATE milestones SET deleted_at=? WHERE id=?`, now(), id)
		return err
	})
}

// WIPCount returns how many active tasks sit in the is_wip column.
func (s *Service) WIPCount() (int, error) {
	var n int
	err := s.readRow(s.ctx(), `
SELECT COUNT(*) FROM tasks t JOIN milestones m ON m.id=t.milestone_id
WHERE t.deleted_at IS NULL AND t.completed_at IS NULL AND m.is_wip=1 AND m.deleted_at IS NULL`).Scan(&n)
	return n, err
}

// ---- helpers ----

func (s *Service) milestoneByID(ctx context.Context, tx *sql.Tx, id string) (Milestone, error) {
	var m Milestone
	var done, wip, rec int
	err := tx.QueryRowContext(ctx,
		`SELECT id, name, sort_order, is_done, is_wip, is_recorded FROM milestones WHERE id=? AND deleted_at IS NULL`, id).
		Scan(&m.ID, &m.Name, &m.SortOrder, &done, &wip, &rec)
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNotFound
	}
	m.IsDone, m.IsWip, m.IsRecorded = done != 0, wip != 0, rec != 0
	return m, err
}

// doneMilestoneID returns the is_done column (first if several).
func (s *Service) doneMilestoneID(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (string, error) {
	var id string
	err := q.QueryRowContext(ctx,
		`SELECT id FROM milestones WHERE is_done=1 AND deleted_at IS NULL ORDER BY sort_order, id LIMIT 1`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		// No done column defined: none — return "" and let callers skip.
		return "", nil
	}
	return id, err
}

// firstMilestoneID returns the topmost column.
func (s *Service) firstMilestoneID(ctx context.Context, tx *sql.Tx) (string, error) {
	var id string
	err := tx.QueryRowContext(ctx,
		`SELECT id FROM milestones ORDER BY sort_order, id LIMIT 1`).Scan(&id)
	return id, err
}

// resetMilestonesTx moves reopened tasks back to the first column.
func (s *Service) resetMilestonesTx(ctx context.Context, tx *sql.Tx, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	first, err := s.firstMilestoneID(ctx, tx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET milestone_id=? WHERE id=?`, first, id); err != nil {
			return err
		}
	}
	return nil
}

// ensureAffected maps "no row changed" to ErrNotFound.
func ensureAffected(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
