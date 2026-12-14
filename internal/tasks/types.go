package tasks

import "database/sql"

type Priority int

const (
	PriorityLow    Priority = 0
	PriorityNormal Priority = 1
	PriorityHigh   Priority = 2
)

type List struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	SortOrder   int64  `json:"sortOrder"`
	CreatedAt   int64  `json:"createdAt"`
	UpdatedAt   int64  `json:"updatedAt"`
	// Outstanding is the count of active (incomplete, undeleted) tasks.
	Outstanding int64 `json:"outstanding"`
}

type Task struct {
	ID          string  `json:"id"`
	ListID      string  `json:"listId"`
	ParentID    *string `json:"parentId"`
	Title       string `json:"title"`
	Description string `json:"description"`
	// DueDate is "YYYY-MM-DD", or "YYYY-MM-DD HH:MM" when a time was given.
	DueDate *string `json:"dueDate"`
	// StartDate / FinishDate are the user's planned span (same format).
	// Neither is required; derived parent ranges come from children instead.
	StartDate  *string `json:"startDate"`
	FinishDate *string `json:"finishDate"`
	// IsGanttMilestone marks the task as a Gantt milestone (a significant
	// point on a timeline) — unrelated to Kanban workflow milestones.
	IsGanttMilestone bool     `json:"isGanttMilestone"`
	Priority         Priority `json:"priority"`
	SortOrder        int64    `json:"sortOrder"`
	CompletedAt      *int64   `json:"completedAt"`
	// ArchivedAt marks explicit archival; ArchivePinned exempts the task from
	// auto-archival. ArchiveAt is the computed auto-archive time (board only).
	ArchivedAt     *int64 `json:"archivedAt"`
	ArchivePinned  bool   `json:"archivePinned"`
	ArchiveAt      *int64 `json:"archiveAt,omitempty"`
	CreatedAt        int64    `json:"createdAt"`
	UpdatedAt        int64    `json:"updatedAt"`
	// IsFocus marks a task the user has chosen to focus on today.
	IsFocus bool `json:"isFocus"`
	// LastOpenedAt is the last time the task's detail was viewed (continuity).
	LastOpenedAt *int64 `json:"lastOpenedAt"`
	// MilestoneID is the workflow column on Kanban boards. Independent of
	// completion state — kept consistent by the completion engine.
	MilestoneID string `json:"milestoneId"`
	// Aggregates for display (direct children only)
	ChildCount          int64 `json:"childCount"`
	CompletedChildCount int64 `json:"completedChildCount"`
	// ChildTitles is populated on board cards for the inline subtask list.
	ChildTitles []string `json:"childTitles,omitempty"`
}

// Milestone is a Kanban workflow column. IsDone marks completion columns
// (cards dragged there go through the completion engine); IsWip marks the
// column a work-in-progress limit applies to.
// FocusSession is one recorded period of focused attention on a task.
// EndedAt is zero while the session is open; readers treat an open
// session as ending at its last heartbeat, so a crash or quit loses at
// most a few minutes rather than inflating the time away.
type FocusSession struct {
	ID        string `json:"id"`
	TaskID    string `json:"taskId"`
	StartedAt int64 `json:"startedAt"`
	LastBeat  int64 `json:"lastBeat"`
	EndedAt   int64 `json:"endedAt"`
}

type Milestone struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	SortOrder  int64  `json:"sortOrder"`
	IsRecorded bool   `json:"isRecorded"`
	IsDone     bool   `json:"isDone"`
	IsWip      bool   `json:"isWip"`
	// Tasks is populated on board responses (nil on plain milestone listing).
	Tasks []Task `json:"tasks,omitempty"`
}

type TaskDetail struct {
	Task       Task   `json:"task"`
	Breadcrumb []Task `json:"breadcrumb"` // ancestors, root first (excludes self)
	Children   []Task `json:"children"`   // active children
	Completed  []Task `json:"completed"`  // completed children
	ListName   string `json:"listName"`
	// DependsOn lists this task's prerequisites (finish-to-start).
	DependsOn []Task `json:"dependsOn,omitempty"`
	// Blocked reports whether any prerequisite is still incomplete.
	Blocked bool `json:"blocked"`
}

type SearchResult struct {
	Task       Task   `json:"task"`
	ListName   string `json:"listName"`
	Breadcrumb []Task `json:"breadcrumb"`
}

func ns(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	x := v.Int64
	return &x
}

func nsStr(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	s := v.String
	return &s
}

func nstr(v *string) sql.NullString {
	if v == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *v, Valid: true}
}
