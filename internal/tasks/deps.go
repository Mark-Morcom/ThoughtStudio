package tasks

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// ErrDependencyCycle rejects an edge that would create a dependency loop.
var ErrDependencyCycle = errors.New("dependency would create a cycle")

// AddDependency records that task must finish after dep (finish-to-start).
// Self-edges and cycles are rejected. Soft-deleted rows cannot be linked.
func (s *Service) AddDependency(taskID, depID string) error {
	if taskID == depID {
		return ErrDependencyCycle
	}
	return s.db.Tx(s.ctx(), func(tx *sql.Tx) error {
		if _, err := s.taskByID(s.ctx(), tx, taskID); err != nil {
			return err
		}
		if _, err := s.taskByID(s.ctx(), tx, depID); err != nil {
			return err
		}
		// Cycle check: dep must not already (transitively) depend on task.
		if err := assertNoPathTx(s.ctx(), tx, taskID, depID); err != nil {
			return err
		}
		_, err := tx.ExecContext(s.ctx(),
			`INSERT INTO task_deps(task_id, depends_on, created_at) VALUES(?,?,?)
			ON CONFLICT(task_id, depends_on) DO UPDATE SET deleted_at=NULL`,
			taskID, depID, now())
		return err
	})
}

// assertNoPathTx walks the dep graph from depID; if taskID is reachable,
// adding taskID→depID would close a cycle.
func assertNoPathTx(ctx context.Context, tx *sql.Tx, taskID, depID string) error {
	seen := map[string]bool{depID: true}
	stack := []string{depID}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if cur == taskID {
			return ErrDependencyCycle
		}
		rows, err := tx.QueryContext(ctx, `SELECT depends_on FROM task_deps WHERE task_id=? AND deleted_at IS NULL`, cur)
		if err != nil {
			return err
		}
		for rows.Next() {
			var d string
			if err := rows.Scan(&d); err != nil {
				rows.Close()
				return err
			}
			if !seen[d] {
				seen[d] = true
				stack = append(stack, d)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}
	return nil
}

// RemoveDependency drops a finish-to-start edge (idempotent).
func (s *Service) RemoveDependency(taskID, depID string) error {
	res, err := s.db.DB().ExecContext(s.ctx(),
		`UPDATE task_deps SET deleted_at=? WHERE task_id=? AND depends_on=? AND deleted_at IS NULL`, now(), taskID, depID)
	if err != nil {
		return err
	}
	return ensureAffected(res)
}

// Dependencies returns the task's prerequisite tasks (active ones only).
func (s *Service) Dependencies(taskID string) ([]Task, error) {
	rows, err := s.db.DB().QueryContext(s.ctx(),
		`SELECT `+taskCols+` FROM tasks t
		 JOIN task_deps d ON d.depends_on=t.id
		 WHERE d.task_id=? AND d.deleted_at IS NULL AND t.deleted_at IS NULL
		 ORDER BY t.sort_order, t.rowid`, taskID)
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

// BlockedBy returns active, incomplete prerequisites for a task.
func (s *Service) BlockedBy(taskID string) ([]Task, error) {
	deps, err := s.Dependencies(taskID)
	if err != nil {
		return nil, err
	}
	out := deps[:0]
	for _, d := range deps {
		if d.CompletedAt == nil {
			out = append(out, d)
		}
	}
	return out, nil
}

// SetDates updates a task's planned start/finish. Empty strings clear.
// Values are stored verbatim — naive local 'YYYY-MM-DD[ HH:MM]'.
func (s *Service) SetDates(id string, start, finish *string) error {
	// Inverted windows are meaningless — validate the effective pair,
	// including the stored counterpart when only one side is being set.
	var curStart, curFinish *string
	if err := s.db.DB().QueryRowContext(s.ctx(), `SELECT start_date,finish_date FROM tasks WHERE id=? AND deleted_at IS NULL`, id).Scan(&curStart, &curFinish); err != nil {
		return err
	}
	effStart, effFinish := curStart, curFinish
	if start != nil {
		effStart = start
	}
	if finish != nil {
		effFinish = finish
	}
	if effStart != nil && effFinish != nil && *effStart != "" && *effFinish != "" && *effFinish < *effStart {
		return errors.New("finish date must not be before the start date")
	}
	res, err := s.db.DB().ExecContext(s.ctx(),
		`UPDATE tasks SET start_date=?, finish_date=?, updated_at=? WHERE id=? AND deleted_at IS NULL`,
		nsStrPtr(start), nsStrPtr(finish), now(), id)
	if err != nil {
		return err
	}
	return ensureAffected(res)
}

// SetGanttMilestone flags/unflags a task as a Gantt milestone.
func (s *Service) SetGanttMilestone(id string, on bool) error {
	v := 0
	if on {
		v = 1
	}
	res, err := s.db.DB().ExecContext(s.ctx(),
		`UPDATE tasks SET is_gantt_milestone=?, updated_at=? WHERE id=? AND deleted_at IS NULL`,
		v, now(), id)
	if err != nil {
		return err
	}
	return ensureAffected(res)
}

// CalendarEntries returns non-deleted tasks carrying any date information
// (due, planned start or finish), plus overdue tasks regardless of range.
// Day/Week/Month/Agenda views all filter client-side from this set.
func (s *Service) CalendarEntries(from, to string) ([]Task, error) {
	rows, err := s.readQuery(s.ctx(),
		`SELECT `+taskCols+` FROM tasks t
		 WHERE t.deleted_at IS NULL AND (
		   substr(t.due_date,1,10) BETWEEN ? AND ?
		   OR substr(t.start_date,1,10) BETWEEN ? AND ?
		   OR substr(t.finish_date,1,10) BETWEEN ? AND ?
		   OR (substr(t.due_date,1,10) < ? AND t.completed_at IS NULL)
		 )
		 ORDER BY t.sort_order, t.rowid`,
		from, to, from, to, from, to, from)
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

// nsStrPtr maps a *string to sql.NullString (nil → NULL).
func nsStrPtr(s *string) sql.NullString {
	if s == nil || strings.TrimSpace(*s) == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: strings.TrimSpace(*s), Valid: true}
}
