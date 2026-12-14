package tasks

import (
	"thoughtcompass/internal/db"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// ---------------------------------------------------------------- settings

func (s *Service) Setting(key string) (string, error) {
	var v string
	err := s.readRow(s.ctx(),
		`SELECT value FROM settings WHERE key=?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *Service) SetSetting(key, value string) error {
	_, err := s.db.DB().ExecContext(s.ctx(),
		`INSERT INTO settings(key,value,updated_at) VALUES(?,?,?)
		 ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
		key, value, now())
	return err
}

func (s *Service) AllSettings() (map[string]string, error) {
	rows, err := s.readQuery(s.ctx(), `SELECT key,value FROM settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- capacity & focus

// Capacity values: "", "low", "normal", "high". Setting key "capacity".
// Focus task id is persisted in setting "focus_task_id".

func (s *Service) SetCapacity(v string) error {
	if v != "low" && v != "normal" && v != "high" && v != "" {
		return errors.New("invalid capacity")
	}
	return s.SetSetting("capacity", v)
}

// SetFocus marks/unmarks a task as chosen for today's attention.
func (s *Service) SetFocus(id string, on bool) error {
	v := 0
	if on {
		v = 1
	}
	res, err := s.db.DB().ExecContext(s.ctx(),
		`UPDATE tasks SET is_focus=?, updated_at=? WHERE id=? AND deleted_at IS NULL`, v, now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// FocusTasks returns active tasks the user marked for today's attention.
func (s *Service) FocusTasks() ([]Task, error) {
	rows, err := s.readQuery(s.ctx(), `
SELECT `+taskCols+` FROM tasks t
WHERE t.deleted_at IS NULL AND t.completed_at IS NULL AND t.is_focus=1
ORDER BY t.sort_order, t.rowid`)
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

// ---------------------------------------------------------------- continuity

// Opened records that the user viewed a task (drives "continue where you
// left off").
func (s *Service) Opened(id string) error {
	_, err := s.db.DB().ExecContext(s.ctx(),
		`UPDATE tasks SET last_opened_at=? WHERE id=? AND deleted_at IS NULL`, now(), id)
	return err
}

// LastOpened returns the most recently viewed active task (nil Task when none).
func (s *Service) LastOpened() (*Task, error) {
	row := s.readRow(s.ctx(), `
SELECT `+taskCols+` FROM tasks t
WHERE t.deleted_at IS NULL AND t.completed_at IS NULL AND t.last_opened_at IS NOT NULL
ORDER BY t.last_opened_at DESC, t.rowid DESC LIMIT 1`)
	t, err := scanTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// FocusTaskID / SetFocusTaskID persist the current Focus Mode task.
func (s *Service) FocusTaskID() (string, error) {
	v, err := s.Setting("focus_task_id")
	if err != nil {
		return "", err
	}
	return v, nil
}

func (s *Service) SetFocusTaskID(id string) error {
	// Focus sessions: the focused task changing — including clearing to
	// zero on exit — is exactly the session boundary. Close whatever
	// session is open, then open a fresh one for the new task. Re-setting
	// the same task keeps its session running.
	if err := s.closeFocusSession(id); err != nil {
		return err
	}
	if id == "" {
		return s.SetSetting("focus_task_id", "")
	}
	if err := s.openFocusSession(id); err != nil {
		return err
	}
	return s.SetSetting("focus_task_id", id)
}

// closeFocusSession ends the open session, if any, unless it already
// belongs to the task focus is moving to.
func (s *Service) closeFocusSession(nextTaskID string) error {
	now := time.Now().Unix()
	_, err := s.db.DB().ExecContext(s.ctx(), `UPDATE focus_sessions SET ended_at=?
		WHERE ended_at=0 AND task_id<>?`, now, nextTaskID)
	return err
}

// openFocusSession starts a session for the task unless one is already open.
func (s *Service) openFocusSession(id string) error {
	var open int
	err := s.db.DB().QueryRowContext(s.ctx(), `SELECT COUNT(1) FROM focus_sessions WHERE ended_at=0`).Scan(&open)
	if err != nil {
		return err
	}
	if open > 0 {
		return nil
	}
	now := time.Now().Unix()
	_, err = s.db.DB().ExecContext(s.ctx(), `INSERT INTO focus_sessions(id, task_id, started_at, last_beat) VALUES(?,?,?,?)`, db.NewUUID(), id, now, now)
	return err
}

// FocusHeartbeat keeps the open session accurate: while focus mode is
// open it refreshes last_beat, so a crash or quit loses at most the
// heartbeat interval rather than inflating time away.
func (s *Service) FocusHeartbeat() error {
	now := time.Now().Unix()
	res, err := s.db.DB().ExecContext(s.ctx(), `UPDATE focus_sessions SET last_beat=? WHERE ended_at=0`, now)
	if err != nil {
		return err
	}
	// No open session but a task is focused (e.g. the session row was lost
	// across an upgrade) — reopen so recording degrades gracefully.
	if n, _ := res.RowsAffected(); n == 0 {
		id, _ := s.FocusTaskID()
		if id != "" {
			return s.openFocusSession(id)
		}
	}
	return nil
}

// FocusSessions returns every recorded session for the given tasks,
// oldest first. Open sessions are interpreted as ending at their last
// heartbeat — never stretched to now.
func (s *Service) focusSessions() (map[string][]FocusSession, error) {
	rows, err := s.readQuery(s.ctx(), `SELECT id, task_id, started_at, last_beat, ended_at FROM focus_sessions ORDER BY task_id, started_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]FocusSession{}
	for rows.Next() {
		var fs FocusSession
		if err := rows.Scan(&fs.ID, &fs.TaskID, &fs.StartedAt, &fs.LastBeat, &fs.EndedAt); err != nil {
			return nil, err
		}
		out[fs.TaskID] = append(out[fs.TaskID], fs)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- home & capture

type HomeData struct {
	LastOpened  *Task  `json:"lastOpened"`
	FocusTasks  []Task `json:"focusTasks"`
	DueToday    []Task `json:"dueToday"`
	Overdue     []Task `json:"overdue"`
	Upcoming    []Task `json:"upcoming"`
	InboxID     string `json:"inboxId"`
	Capacity    string `json:"capacity"`
	FocusTaskID string `json:"focusTaskId"`
	// Optional dashboard components (presentation-only; features are
	// unaffected by whether these sections are displayed).
	InProgress []Task           `json:"inProgress"`
	Recent     []Task           `json:"recent"`
	BoardStrip []MilestoneCount `json:"boardStrip"`
	WeekStrip  []DayStrip       `json:"weekStrip"`
}

// MilestoneCount pairs a board column with its active task count.
type MilestoneCount struct {
	Milestone
	Count int `json:"count"`
}

// DayStrip is one day on the dashboard calendar strip.
type DayStrip struct {
	Date  string `json:"date"`
	Count int    `json:"count"`
}

// Home gathers everything the simplified landing view needs in one call.
func (s *Service) Home() (HomeData, error) {
	var h HomeData
	var err error
	h.LastOpened, err = s.LastOpened()
	if err != nil {
		return h, err
	}
	h.FocusTasks, err = s.FocusTasks()
	if err != nil {
		return h, err
	}
	today := s.Today()
	if h.DueToday, err = s.dueOn(today); err != nil {
		return h, err
	}
	if h.Overdue, err = s.DueOnOrBefore(today, true); err != nil {
		return h, err
	}
	if h.Upcoming, err = s.upcoming(today); err != nil {
		return h, err
	}
	h.InboxID, err = s.inboxID()
	if err != nil {
		return h, err
	}
	h.Capacity, _ = s.Setting("capacity")
	h.FocusTaskID, _ = s.FocusTaskID()
	if h.InProgress, err = s.inProgress(); err != nil {
		return h, err
	}
	if h.Recent, err = s.recentlyTouched(); err != nil {
		return h, err
	}
	if h.BoardStrip, err = s.boardStrip(); err != nil {
		return h, err
	}
	h.WeekStrip, err = s.weekStrip(today)
	return h, err
}

// inProgress returns active tasks sitting in WIP-limited board columns.
func (s *Service) inProgress() ([]Task, error) {
	return s.tasksWhere(`
JOIN milestones m ON m.id = t.milestone_id AND m.is_wip = 1
WHERE t.deleted_at IS NULL AND t.completed_at IS NULL
ORDER BY t.updated_at DESC LIMIT 8`)
}

// recentlyTouched returns active tasks by last-opened/updated recency.
func (s *Service) recentlyTouched() ([]Task, error) {
	return s.tasksWhere(`
WHERE t.deleted_at IS NULL AND t.completed_at IS NULL
ORDER BY COALESCE(t.last_opened_at, t.updated_at) DESC LIMIT 8`)
}

func (s *Service) tasksWhere(clause string) ([]Task, error) {
	rows, err := s.readQuery(s.ctx(), `SELECT `+taskCols+` FROM tasks t `+clause)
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

// boardStrip counts active tasks per milestone column.
func (s *Service) boardStrip() ([]MilestoneCount, error) {
	ms, err := s.Milestones()
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	rows, err := s.readQuery(s.ctx(), `
SELECT milestone_id, COUNT(*) FROM tasks
WHERE deleted_at IS NULL AND completed_at IS NULL GROUP BY milestone_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			rows.Close()
			return nil, err
		}
		counts[id] = n
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	out := make([]MilestoneCount, 0, len(ms))
	for _, m := range ms {
		out = append(out, MilestoneCount{Milestone: m, Count: counts[m.ID]})
	}
	return out, nil
}

// weekStrip counts dated activity for each of the next 7 days.
func (s *Service) weekStrip(today string) ([]DayStrip, error) {
	tm, _ := time.Parse("2006-01-02", today)
	end := tm.AddDate(0, 0, 6).Format("2006-01-02")
	ts, err := s.CalendarEntries(today, end)
	if err != nil {
		return nil, err
	}
	out := make([]DayStrip, 0, 7)
	for i := 0; i < 7; i++ {
		day := tm.AddDate(0, 0, i).Format("2006-01-02")
		n := 0
		for _, t := range ts {
			for _, d := range []*string{t.DueDate, t.StartDate, t.FinishDate} {
				if d != nil && len(*d) >= 10 && (*d)[:10] == day {
					n++
					break
				}
			}
		}
		out = append(out, DayStrip{Date: day, Count: n})
	}
	return out, nil
}

func (s *Service) dueOn(today string) ([]Task, error) {
	rows, err := s.readQuery(s.ctx(), `
SELECT `+taskCols+` FROM tasks t
WHERE t.deleted_at IS NULL AND t.completed_at IS NULL AND t.due_date IS NOT NULL
  AND date(t.due_date) = ?
ORDER BY t.sort_order`, today)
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

// upcoming returns active tasks due in the next 7 days (excluding today).
func (s *Service) upcoming(today string) ([]Task, error) {
	week := time.Now().AddDate(0, 0, 7).Format("2006-01-02")
	rows, err := s.readQuery(s.ctx(), `
SELECT `+taskCols+` FROM tasks t
WHERE t.deleted_at IS NULL AND t.completed_at IS NULL AND t.due_date IS NOT NULL
  AND date(t.due_date) > ? AND date(t.due_date) <= ?
ORDER BY date(t.due_date), t.sort_order LIMIT 50`, today, week)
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

// inboxID returns the id of the capture inbox list, creating it lazily.
func (s *Service) inboxID() (string, error) {
	if s.environmentID != "" {
		id, _, err := s.captureDestination()
		if errors.Is(err, ErrScopeDestination) {
			return "", nil
		}
		return id, err
	}
	var id string
	err := s.readRow(s.ctx(),
		`SELECT id FROM lists WHERE name='Inbox' AND deleted_at IS NULL LIMIT 1`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		l, err := s.CreateList("Inbox", "Captured tasks — organise when ready.")
		if err != nil {
			return "", err
		}
		return l.ID, nil
	}
	return id, err
}

// QuickCapture saves a task into Inbox with no decisions required.
func (s *Service) QuickCapture(text string) (Task, error) {
	if s.environmentID != "" {
		id, parent, err := s.captureDestination()
		if err != nil {
			return Task{}, err
		}
		return s.CreateTask(id, parent, text)
	}
	id, err := s.inboxID()
	if err != nil {
		return Task{}, err
	}
	return s.CreateTask(id, nil, text)
}

// RestoreDeleted undeletes a task and its whole subtree (undo for delete).
func (s *Service) RestoreDeleted(id string) error {
	return s.db.Tx(s.ctx(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(s.ctx(), `
WITH RECURSIVE sub(sid) AS (
    SELECT id FROM tasks WHERE id = ?
    UNION ALL
    SELECT t.id FROM tasks t JOIN sub ON t.parent_id = sub.sid
)
UPDATE tasks SET deleted_at=NULL, updated_at=?
WHERE id IN (SELECT sid FROM sub) AND deleted_at IS NOT NULL`, id, now())
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return logEventTx(s.ctx(), tx, id, "restored", "")
	})
}

// PostponeTask moves the due date forward by days. If the task is overdue or
// has no date, it is moved to today+days; a stored time-of-day is preserved.
func (s *Service) PostponeTask(id string, days int) error {
	if days < 1 {
		return errors.New("days must be >= 1")
	}
	t, err := s.taskByID(s.ctx(), s.db.DB(), id)
	if err != nil {
		return err
	}
	base := time.Now()
	if t.DueDate != nil && len(*t.DueDate) >= 10 && (*t.DueDate)[:10] > s.Today() {
		if d, err := time.Parse("2006-01-02", (*t.DueDate)[:10]); err == nil {
			base = d
		}
	}
	nd := base.AddDate(0, 0, days)
	newDue := nd.Format("2006-01-02")
	if t.DueDate != nil && len(*t.DueDate) > 10 {
		newDue += (*t.DueDate)[10:]
	}
	_, err = s.db.DB().ExecContext(s.ctx(),
		`UPDATE tasks SET due_date=?, updated_at=? WHERE id=?`, newDue, now(), id)
	return err
}

// Breakdown creates multiple ordered subtasks under a parent in one shot.
func (s *Service) Breakdown(parentID string, steps []string) ([]Task, error) {
	parent, err := s.taskByID(s.ctx(), s.db.DB(), parentID)
	if err != nil {
		return nil, err
	}
	out := []Task{}
	for _, step := range steps {
		step = strings.TrimSpace(step)
		if step == "" {
			continue
		}
		t, err := s.CreateTask(parent.ListID, &parentID, step)
		if err != nil {
			return out, err
		}
		out = append(out, t)
	}
	return out, nil
}
