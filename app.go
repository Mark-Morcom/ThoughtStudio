package main

import (
	"fmt"
	"strings"
	"time"

	"thoughtcompass/internal/db"
	"thoughtcompass/internal/tasks"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// TaskService is the Go service bound to the frontend. All methods are
// callable from JS as TaskService.<Method>.
type TaskService struct {
	svc    *tasks.Service
	window *application.WebviewWindow
}

func NewTaskService(svc *tasks.Service) *TaskService { return &TaskService{svc: svc} }

// scoped returns the task service bound to a working environment's
// organisational scope. "" / "everything" = unscoped shared database.
func (s *TaskService) scoped(envID string) *tasks.Service {
	if envID == "" || envID == "everything" {
		return s.svc
	}
	return s.svc.InEnvironment(envID)
}

func (s *TaskService) Lists(envID string) ([]tasks.List, error) {
	return s.scoped(envID).Lists()
}
func (s *TaskService) CreateList(envID, name, description string) (tasks.List, error) {
	return s.scoped(envID).CreateList(name, description)
}
func (s *TaskService) RenameList(envID string, id string, name string) error {
	return s.scoped(envID).RenameList(id, name)
}
func (s *TaskService) DeleteList(envID string, id string) error { return s.scoped(envID).DeleteList(id) }
func (s *TaskService) ReorderLists(envID string, ids []string) error {
	return s.scoped(envID).ReorderLists(ids)
}

func (s *TaskService) TasksIn(envID string, listID string, parentID *string) ([]tasks.Task, error) {
	return s.scoped(envID).TasksIn(listID, parentID)
}
func (s *TaskService) AllTasks(envID string) ([]tasks.Task, error) {
	return s.scoped(envID).AllTasks()
}
func (s *TaskService) Completed(envID string) ([]tasks.Task, error) {
	return s.scoped(envID).Archived()
}
func (s *TaskService) Archived(envID string) ([]tasks.Task, error) {
	return s.scoped(envID).Archived()
}
func (s *TaskService) ArchiveTask(envID, id string) error {
	return s.scoped(envID).ArchiveTask(id)
}
func (s *TaskService) UnarchiveTask(envID, id string) error {
	return s.scoped(envID).UnarchiveTask(id)
}
func (s *TaskService) SetArchivePinned(envID, id string, pinned bool) error {
	return s.scoped(envID).SetArchivePinned(id, pinned)
}
func (s *TaskService) CompletedSince(envID string, since int64) (int64, error) {
	return s.scoped(envID).CompletedSince(since)
}
func (s *TaskService) Detail(envID string, id string) (tasks.TaskDetail, error) {
	return s.scoped(envID).Detail(id)
}
func (s *TaskService) Search(envID, q string) ([]tasks.SearchResult, error) {
	return s.scoped(envID).Search(q)
}
func (s *TaskService) TodayTasks(envID string) ([]tasks.Task, error) {
	return s.scoped(envID).DueOnOrBefore(todayStr(), false)
}
func (s *TaskService) OverdueTasks(envID string) ([]tasks.Task, error) {
	return s.scoped(envID).DueOnOrBefore(todayStr(), true)
}

// ---- cognitive support ----

func (s *TaskService) Home(envID string) (tasks.HomeData, error) { return s.scoped(envID).Home() }
func (s *TaskService) Assistant(envID string) (tasks.AssistantData, error) {
	return s.scoped(envID).Assistant()
}
func (s *TaskService) SetCapacity(v string) error       { return s.svc.SetCapacity(v) }
func (s *TaskService) SetFocus(id string, on bool) error { return s.svc.SetFocus(id, on) }
func (s *TaskService) SetFocusTaskID(id string) error    { return s.svc.SetFocusTaskID(id) }
func (s *TaskService) QuickCapture(envID, text string) (tasks.Task, error) {
	return s.scoped(envID).QuickCapture(text)
}
func (s *TaskService) Breakdown(envID string, parentID string, steps []string) ([]tasks.Task, error) {
	return s.scoped(envID).Breakdown(parentID, steps)
}
func (s *TaskService) Settings() (map[string]string, error) { return s.svc.AllSettings() }
func (s *TaskService) SetSetting(k, v string) error         { return s.svc.SetSetting(k, v) }
func (s *TaskService) WorkspaceSession() (tasks.WorkspaceSession, error) {
	return s.svc.WorkspaceSession()
}
func (s *TaskService) SaveWorkspaceSession(payload string, revision int64) (int64, error) {
	return s.svc.SaveWorkspaceSession(payload, revision)
}
func (s *TaskService) Environments() ([]tasks.Environment, error) { return s.svc.Environments() }
func (s *TaskService) ActiveEnvironment() (string, error)         { return s.svc.ActiveEnvironment() }
func (s *TaskService) CreateEnvironment(name string) (tasks.Environment, error) {
	return s.svc.CreateEnvironment(name)
}
func (s *TaskService) CreateEnvironmentFromSession(name, payload string) (tasks.Environment, error) {
	return s.svc.CreateEnvironmentFromSession(name, payload)
}
func (s *TaskService) RenameEnvironment(id, previousName, name string) error {
	return s.svc.RenameEnvironment(id, previousName, name)
}
func (s *TaskService) ActivateEnvironment(id string, revision int64) error {
	return s.svc.ActivateEnvironment(id, revision)
}
func (s *TaskService) DeleteEnvironment(id string, revision int64) error {
	return s.svc.DeleteEnvironment(id, revision)
}
func (s *TaskService) EnvironmentSession(id string) (tasks.WorkspaceSession, error) {
	return s.svc.EnvironmentSession(id)
}
func (s *TaskService) SaveEnvironmentSession(id, payload string, revision int64) (int64, error) {
	return s.svc.SaveEnvironmentSession(id, payload, revision)
}
func (s *TaskService) EnvironmentHistory(id string) ([]tasks.EnvironmentSnapshot, error) {
	return s.svc.EnvironmentHistory(id)
}
func (s *TaskService) RestoreEnvironmentSession(id string, historyRevision, revision int64) (int64, error) {
	return s.svc.RestoreEnvironmentSession(id, historyRevision, revision)
}
func (s *TaskService) EnvironmentScope(id string) (tasks.EnvironmentScope, error) {
	return s.svc.EnvironmentScope(id)
}
func (s *TaskService) SaveEnvironmentScope(id, mode string, listIDs, rootIDs []string, defaultListID, defaultParentID string, revision int64) (tasks.EnvironmentScope, error) {
	return s.svc.SaveEnvironmentScope(id, tasks.EnvironmentScope{
		Mode: mode, ListIDs: listIDs, RootIDs: rootIDs,
		DefaultListID: defaultListID, DefaultParentID: defaultParentID, Revision: revision,
	})
}

// ---- experience modes (presentation only) ----

func (s *TaskService) ActiveExperience() (string, error)   { return s.svc.ActiveExperience() }
func (s *TaskService) SetActiveExperience(id string) error { return s.svc.SetActiveExperience(id) }
func (s *TaskService) ExperienceState(id string) (tasks.ExperienceSession, error) {
	return s.svc.ExperienceState(id)
}
func (s *TaskService) SaveExperienceState(id, payload string, revision int64) (int64, error) {
	return s.svc.SaveExperienceState(id, payload, revision)
}
func (s *TaskService) ExperienceHistory(id string) ([]tasks.ExperienceSnapshot, error) {
	return s.svc.ExperienceHistory(id)
}
func (s *TaskService) RestoreExperienceState(id string, historyRevision, revision int64) (int64, error) {
	return s.svc.RestoreExperienceState(id, historyRevision, revision)
}

// SetThemeMode adjusts the native window background to match the UI theme.
func (s *TaskService) SetThemeMode(dark bool) {
	if s.window == nil {
		return
	}
	if dark {
		s.window.SetBackgroundColour(application.NewRGB(28, 27, 25))
	} else {
		s.window.SetBackgroundColour(application.NewRGB(250, 250, 248))
	}
}
func (s *TaskService) RestoreTask(id string) error { return s.svc.RestoreDeleted(id) }

// ---- kanban ----

func (s *TaskService) Board(envID string, listID, parentID string) ([]tasks.Milestone, error) {
	var l, p *string
	if listID != "" {
		l = &listID
	}
	if parentID != "" {
		p = &parentID
	}
	return s.scoped(envID).Board(l, p)
}
func (s *TaskService) Milestones() ([]tasks.Milestone, error) { return s.svc.Milestones() }
func (s *TaskService) SetMilestone(id, milestoneID string) error {
	return s.svc.SetMilestone(id, milestoneID)
}
func (s *TaskService) CreateMilestone(name string, recorded bool) (tasks.Milestone, error) {
	return s.svc.CreateMilestone(name, recorded)
}
func (s *TaskService) SetMilestoneRecorded(id string, recorded bool) error {
	return s.svc.SetMilestoneRecorded(id, recorded)
}
func (s *TaskService) FocusHeartbeat() error { return s.svc.FocusHeartbeat() }
func (s *TaskService) RenameMilestone(id string, name string) error {
	return s.svc.RenameMilestone(id, name)
}
func (s *TaskService) ReorderMilestones(ids []string) error {
	return s.svc.ReorderMilestones(ids)
}
func (s *TaskService) DeleteMilestone(id string) error     { return s.svc.DeleteMilestone(id) }
func (s *TaskService) WIPCount(envID string) (int, error) { return s.scoped(envID).WIPCount() }

// ---- events ----

func (s *TaskService) CreateEvent(envID, title, day string, endDay string, startMin, endMin int, hasTime bool, recurrence, until, notes string) (tasks.Event, error) {
	var ed, un *string
	if endDay != "" {
		ed = &endDay
	}
	if until != "" {
		un = &until
	}
	var sm, em *int
	if hasTime {
		sm, em = &startMin, &endMin
	}
	return s.scoped(envID).CreateEvent(title, day, ed, sm, em, recurrence, un, notes)
}
func (s *TaskService) UpdateEvent(envID string, e tasks.Event) error {
	return s.scoped(envID).UpdateEvent(e)
}
func (s *TaskService) DeleteEvent(envID string, id string) error { return s.scoped(envID).DeleteEvent(id) }
func (s *TaskService) EventsIn(envID, from, to string) ([]tasks.EventOccurrence, error) {
	return s.scoped(envID).EventsIn(from, to)
}

// ---- dates & dependencies ----

// SetDates updates a task's planned start/finish (empty string clears).
func (s *TaskService) SetDates(id string, start, finish string) error {
	var sp, fp *string
	if strings.TrimSpace(start) != "" {
		sp = &start
	}
	if strings.TrimSpace(finish) != "" {
		fp = &finish
	}
	return s.svc.SetDates(id, sp, fp)
}
func (s *TaskService) SetGanttMilestone(id string, on bool) error {
	return s.svc.SetGanttMilestone(id, on)
}
func (s *TaskService) AddDependency(taskID, depID string) error {
	return s.svc.AddDependency(taskID, depID)
}
func (s *TaskService) RemoveDependency(taskID, depID string) error {
	return s.svc.RemoveDependency(taskID, depID)
}
func (s *TaskService) Dependencies(envID string, taskID string) ([]tasks.Task, error) {
	return s.scoped(envID).Dependencies(taskID)
}
func (s *TaskService) CalendarEntries(envID, from, to string) ([]tasks.Task, error) {
	return s.scoped(envID).CalendarEntries(from, to)
}
func (s *TaskService) Gantt(envID string, listID string) (tasks.GanttView, error) {
	var l *string
	if listID != "" {
		l = &listID
	}
	return s.scoped(envID).Gantt(l)
}
func (s *TaskService) Activity(envID string, listID string) ([]tasks.ActivityRow, error) {
	var l *string
	if listID != "" {
		l = &listID
	}
	return s.scoped(envID).Activity(l)
}
func (s *TaskService) PostponeTask(id string, days int) error {
	return s.svc.PostponeTask(id, days)
}

func (s *TaskService) CreateTask(envID string, listID string, parentID *string, title string) (tasks.Task, error) {
	return s.scoped(envID).CreateTask(listID, parentID, title)
}
func (s *TaskService) UpdateTask(id string, title, description string, dueDate *string, priority int) error {
	return s.svc.UpdateTask(id, title, description, dueDate, tasks.Priority(priority))
}
func (s *TaskService) CompleteTask(id string) error { return s.svc.CompleteTask(id) }
func (s *TaskService) ReopenTask(id string) error   { return s.svc.ReopenTask(id) }
func (s *TaskService) DeleteTask(id string) error   { return s.svc.DeleteTask(id) }
func (s *TaskService) MoveTask(id, listID string, parentID *string, index int) error {
	return s.svc.MoveTask(id, listID, parentID, index)
}
func (s *TaskService) ReorderTasks(listID string, parentID *string, ids []string) error {
	return s.svc.ReorderTasks(listID, parentID, ids)
}

func todayStr() string { return time.Now().Format("2006-01-02") }

// BackupService exposes local backup/restore with native file dialogs.
type BackupService struct {
	db  *db.DB
	app *application.App
}

func NewBackupService(d *db.DB, app *application.App) *BackupService {
	return &BackupService{db: d, app: app}
}

// DatabasePath returns the location of tasks.db for display in settings.
func (b *BackupService) DatabasePath() string { return b.db.Path() }

// CreateBackup shows a save dialog and writes a consistent backup.
// Returns the written path, or "" if the user cancelled.
func (b *BackupService) CreateBackup() (string, error) {
	path, err := b.app.Dialog.SaveFile().
		SetMessage("Choose a location for the tasks backup").
		SetFilename(fmt.Sprintf("thoughtcompass-backup-%s.db", time.Now().Format("2006-01-02-150405"))).
		AddFilter("SQLite database", "*.db").
		CanCreateDirectories(true).
		PromptForSingleSelection()
	if err != nil {
		return "", err
	}
	if path == "" {
		return "", nil
	}
	if err := b.db.BackupTo(path); err != nil {
		return "", err
	}
	return path, nil
}

// RestoreBackup shows an open dialog, validates the file, takes a safety
// backup of the current database, and restores. Returns "" on cancel.
func (b *BackupService) RestoreBackup() (string, error) {
	path, err := b.app.Dialog.OpenFile().
		SetTitle("Restore tasks database").
		AddFilter("SQLite database", "*.db;*.db-pre-backup;*.backup").
		PromptForSingleSelection()
	if err != nil {
		return "", err
	}
	if path == "" {
		return "", nil
	}
	if err := b.db.Restore(path); err != nil {
		return "", fmt.Errorf("restore failed: %w", err)
	}
	return path, nil
}
