package tasks

import (
	"database/sql"
	"errors"
	"strconv"
)

// Completion archive lifecycle: a completed task lives in the board's Done
// column for a retention window, then leaves the board for the Archive.
//
// Archival is derived, not swept: a task is archived when
//   - archived_at is set (explicit "archive now"), or
//   - completed_at is older than the retention window and archive_pinned=0.
//
// Restoring clears archived_at and pins the task so the retention clock
// does not immediately reclaim it; unpinning hands it back to the clock.
// The state columns (archived_at, archive_pinned) follow the same
// soft-state/event discipline as deletion tombstones so sync can carry it.

// Setting "archive_retention_hours": "" or absent = 48 (default), "0" =
// archive immediately, "-1" = never auto-archive, otherwise hours.
func (s *Service) archiveRetentionHours() int64 {
	v, _ := s.Setting("archive_retention_hours")
	if v == "" {
		return 48
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 48
	}
	return n
}

// archiveClause returns the SQL predicate "task is archived", plus args.
// alias is the tasks table alias ("t").
func (s *Service) archiveClause(alias string) (string, []any) {
	clause := alias + `.archived_at IS NOT NULL`
	if h := s.archiveRetentionHours(); h >= 0 {
		clause += ` OR (` + alias + `.completed_at IS NOT NULL AND ` +
			alias + `.archive_pinned=0 AND ` + alias + `.completed_at <= ?)`
		return clause, []any{now() - h*3600}
	}
	return clause, nil
}

// archiveAt returns the unix time a completed task will auto-archive, or
// nil when it never will (pinned, already archived, retention "never").
// retentionHours is hoisted by the caller — this runs per row while a query
// may still be open, so it must not touch the database.
func (s *Service) archiveAt(t *Task, retentionHours int64) {
	if t.CompletedAt == nil || t.ArchivePinned || t.ArchivedAt != nil || retentionHours < 0 {
		return
	}
	at := *t.CompletedAt + retentionHours*3600
	t.ArchiveAt = &at
}

// Archived returns archive roots: archived tasks with no archived ancestor,
// so each entry stands for its whole completed subtree.
func (s *Service) Archived() ([]Task, error) {
	arch, args := s.archiveClause("t")
	archP, argsP := s.archiveClause("p")
	rows, err := s.readQuery(s.ctx(), `
WITH archived_roots(id) AS (
    SELECT t.id FROM tasks t
    WHERE t.deleted_at IS NULL AND (`+arch+`)
      AND NOT EXISTS (
          SELECT 1 FROM tasks p
          WHERE p.id = t.parent_id AND p.deleted_at IS NULL AND (`+archP+`))
)
SELECT `+taskCols+` FROM tasks t JOIN archived_roots r ON t.id=r.id
ORDER BY t.completed_at DESC`, append(args, argsP...)...)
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

// ArchiveTask explicitly archives a completed task.
func (s *Service) ArchiveTask(id string) error {
	return s.db.Tx(s.ctx(), func(tx *sql.Tx) error {
		t, err := s.taskByID(s.ctx(), tx, id)
		if err != nil {
			return err
		}
		if t.CompletedAt == nil {
			return errors.New("task is not completed")
		}
		if t.ArchivedAt != nil {
			return nil // idempotent
		}
		if _, err := tx.ExecContext(s.ctx(),
			`UPDATE tasks SET archived_at=?, updated_at=? WHERE id=?`, now(), now(), id); err != nil {
			return err
		}
		return logEventTx(s.ctx(), tx, id, "archived", "")
	})
}

// UnarchiveTask restores an archived task to the board's completed column.
// The task is pinned so it is not immediately reclaimed by the retention
// window it already exceeded.
func (s *Service) UnarchiveTask(id string) error {
	return s.db.Tx(s.ctx(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(s.ctx(),
			`UPDATE tasks SET archived_at=NULL, archive_pinned=1, updated_at=?
			 WHERE id=? AND completed_at IS NOT NULL AND deleted_at IS NULL`, now(), id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return logEventTx(s.ctx(), tx, id, "unarchived", "")
	})
}

// SetArchivePinned pins or unpins a completed task against auto-archival.
func (s *Service) SetArchivePinned(id string, pinned bool) error {
	v := 0
	kind := "archive_unpinned"
	if pinned {
		v = 1
		kind = "archive_pinned"
	}
	return s.db.Tx(s.ctx(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(s.ctx(),
			`UPDATE tasks SET archive_pinned=?, updated_at=?
			 WHERE id=? AND completed_at IS NOT NULL AND deleted_at IS NULL`, v, now(), id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return logEventTx(s.ctx(), tx, id, kind, "")
	})
}

// CompletedSince counts tasks completed since the given unix time — the
// completion-history summary that keeps archived work acknowledged.
func (s *Service) CompletedSince(since int64) (int64, error) {
	var n int64
	err := s.readRow(s.ctx(),
		`SELECT COUNT(*) FROM tasks WHERE deleted_at IS NULL AND completed_at >= ?`, since).Scan(&n)
	return n, err
}
