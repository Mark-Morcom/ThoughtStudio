package tasks

import (
	"thoughtcompass/internal/db"
	"context"
	"database/sql"
	"errors"
	"time"
)

var (
	ErrNotFound        = errors.New("not found")
	ErrHasOpenChildren = errors.New("task has incomplete subtasks")
	ErrCircular        = errors.New("cannot move a task into its own descendant")
	ErrListHasTasks    = errors.New("list still has tasks")
	ErrTitleRequired   = errors.New("title is required")
)

const taskCols = `t.id, t.list_id, t.parent_id, t.title, t.description, t.due_date,
	t.priority, t.sort_order, t.completed_at, t.created_at, t.updated_at,
	t.is_focus, t.last_opened_at, t.milestone_id, t.start_date, t.finish_date,
	t.is_gantt_milestone, t.archived_at, t.archive_pinned`

func scanTask(row interface{ Scan(...any) error }) (Task, error) {
	var t Task
	var parent sql.NullString
	var completed, lastOpened, archived sql.NullInt64
	var due, start, finish sql.NullString
	var focus, milestone, pinned int
	err := row.Scan(&t.ID, &t.ListID, &parent, &t.Title, &t.Description, &due,
		&t.Priority, &t.SortOrder, &completed, &t.CreatedAt, &t.UpdatedAt,
		&focus, &lastOpened, &t.MilestoneID, &start, &finish, &milestone,
		&archived, &pinned)
	if err != nil {
		return t, err
	}
	t.ParentID = nsStr(parent)
	t.DueDate = nsStr(due)
	t.StartDate = nsStr(start)
	t.FinishDate = nsStr(finish)
	t.CompletedAt = ns(completed)
	t.LastOpenedAt = ns(lastOpened)
	t.ArchivedAt = ns(archived)
	t.ArchivePinned = pinned != 0
	t.IsFocus = focus != 0
	t.IsGanttMilestone = milestone != 0
	return t, nil
}

// scanTaskAgg scans a taskCols row followed by child/completed-child counts.
func scanTaskAgg(row interface{ Scan(...any) error }) (Task, error) {
	var t Task
	var parent sql.NullString
	var completed, lastOpened, archived sql.NullInt64
	var due, start, finish sql.NullString
	var focus, milestone, pinned int
	err := row.Scan(&t.ID, &t.ListID, &parent, &t.Title, &t.Description, &due,
		&t.Priority, &t.SortOrder, &completed, &t.CreatedAt, &t.UpdatedAt,
		&focus, &lastOpened, &t.MilestoneID, &start, &finish, &milestone,
		&archived, &pinned, &t.ChildCount, &t.CompletedChildCount)
	if err != nil {
		return t, err
	}
	t.ParentID = nsStr(parent)
	t.DueDate = nsStr(due)
	t.StartDate = nsStr(start)
	t.FinishDate = nsStr(finish)
	t.CompletedAt = ns(completed)
	t.LastOpenedAt = ns(lastOpened)
	t.ArchivedAt = ns(archived)
	t.ArchivePinned = pinned != 0
	t.IsFocus = focus != 0
	t.IsGanttMilestone = milestone != 0
	return t, nil
}

func now() int64 { return time.Now().Unix() }

// ancestors returns ancestor ids of task id, parent first, root last.
func ancestorIDs(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, id string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `
WITH RECURSIVE anc(aid) AS (
    SELECT parent_id FROM tasks WHERE id = ?
    UNION ALL
    SELECT t.parent_id FROM tasks t JOIN anc ON t.id = anc.aid
    WHERE anc.aid IS NOT NULL
)
SELECT aid FROM anc WHERE aid IS NOT NULL`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// descendantIDs returns all descendant ids of task id (not including id).
func descendantIDs(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, id string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `
WITH RECURSIVE sub(sid) AS (
    SELECT id FROM tasks WHERE parent_id = ? AND deleted_at IS NULL
    UNION ALL
    SELECT t.id FROM tasks t JOIN sub ON t.parent_id = sub.sid
    WHERE t.deleted_at IS NULL
)
SELECT sid FROM sub`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var x string
		if err := rows.Scan(&x); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// reopenChain clears completed_at on the given ids (no-op for empty).
func reopenTx(ctx context.Context, tx *sql.Tx, ids []string) error {
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx,
			`UPDATE tasks SET completed_at=NULL, archived_at=NULL, archive_pinned=0, updated_at=? WHERE id=?`, now(), id); err != nil {
			return err
		}
		if err := logEventTx(ctx, tx, id, "reopened", ""); err != nil {
			return err
		}
	}
	return nil
}

// logEventTx records a lifecycle event for the activity timeline. Failures
// must not break the underlying operation's transaction.
func logEventTx(ctx context.Context, tx *sql.Tx, taskID string, kind, detail string) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO task_events(id, task_id, kind, detail, at) VALUES(?,?,?,?,?)`,
		db.NewUUID(), taskID, kind, detail, now())
	return err
}

// cascadeCompleteTx walks ancestors of id and marks each completed while every
// direct child is complete. Stops at the first ancestor that is not eligible.
// Cascaded parents are also moved to the done milestone.
func cascadeCompleteTx(ctx context.Context, tx *sql.Tx, id, doneMilestone string) error {
	ancs, err := ancestorIDs(ctx, tx, id)
	if err != nil {
		return err
	}
	for _, a := range ancs {
		var open int64
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM tasks WHERE parent_id=? AND deleted_at IS NULL AND completed_at IS NULL`,
			a).Scan(&open); err != nil {
			return err
		}
		if open > 0 {
			return nil // chain broken; ancestors above are unaffected
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE tasks SET completed_at=?, updated_at=? WHERE id=? AND completed_at IS NULL`,
			now(), now(), a); err != nil {
			return err
		}
		if err := logEventTx(ctx, tx, a, "completed", ""); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET milestone_id=? WHERE id=?`, doneMilestone, a); err != nil {
			return err
		}
	}
	return nil
}
