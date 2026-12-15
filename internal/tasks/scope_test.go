package tasks

import "testing"

func TestScopesApplyConsistentlyToEveryView(t *testing.T) {
	s, done := svc(t)
	defer done()
	first, _ := s.CreateList("Scoped list", "")
	secondList, _ := s.CreateList("Other list", "")
	included, _ := s.CreateTask(first.ID, nil, "Included due tomorrow")
	included2, _ := s.CreateTask(first.ID, nil, "Included subroot")
	if err := s.SetDates(included2.ID, strPtr("2030-01-01"), nil); err != nil {
		t.Fatal(err)
	}
	excluded, _ := s.CreateTask(secondList.ID, nil, "Excluded")
	env, _ := s.CreateEnvironment("View scope")
	if _, err := s.SaveEnvironmentScope(env.ID, EnvironmentScope{Mode: "selected", ListIDs: []string{first.ID}}); err != nil {
		t.Fatal(err)
	}
	scoped := s.InEnvironment(env.ID)
	onlyID := func(rows []Task) []string {
		ids := make([]string, 0, len(rows))
		for _, t := range rows {
			ids = append(ids, t.ID)
		}
		return ids
	}
	if all, err := scoped.AllTasks(); err != nil || len(all) != 2 || all[0].ID != included.ID || all[1].ID != included2.ID {
		t.Fatalf("AllTasks: %+v %v", all, err)
	}
	if search, err := scoped.Search("Included"); err != nil || len(search) != 2 {
		t.Fatalf("Search: %+v %v", search, err)
	}
	if due, err := scoped.DueOnOrBefore("2100-01-01", false); err != nil || len(due) != 1 || due[0].ID != included.ID {
		t.Fatalf("Due: %+v %v", due, err)
	}
	if detail, err := scoped.Detail(included.ID); err != nil || detail.Task.ID != included.ID {
		t.Fatalf("Detail: %+v %v", detail, err)
	}
	if _, err := scoped.Detail(excluded.ID); err == nil {
		t.Fatal("out-of-scope detail accessible")
	}
	if gantt, err := scoped.Gantt(nil); err != nil || len(gantt.Rows) != 2 || gantt.Rows[1].Task.ID != included2.ID {
		t.Fatalf("Gantt: %+v %v", gantt.Rows, err)
	}
	if ganttScoped, err := scoped.Gantt(&secondList.ID); err != nil || len(ganttScoped.Rows) != 0 {
		t.Fatalf("explicit Gantt scope leaked: %+v %v", ganttScoped.Rows, err)
	}
	activity, _ := scoped.Activity(nil)
	if len(activity) != 2 || activity[1].Task.ID != included2.ID {
		t.Fatalf("Activity: %+v", activity)
	}
	board, _ := scoped.Board(nil, nil)
	if got := len(board[0].Tasks); got != 2 {
		t.Fatalf("Board visible roots: %d", got)
	}
	if calendar, err := scoped.CalendarEntries("2025-01-01", "2100-01-01"); err != nil || len(calendar) != 2 {
		t.Fatalf("Calendar: %+v %v", onlyID(calendar), err)
	}
	if home, err := scoped.Home(); err != nil || len(home.DueToday)+len(home.Overdue) != 0 || len(home.Upcoming) != 1 || home.Upcoming[0].ID != included.ID || len(home.Recent) != 2 {
		t.Fatalf("Home leaked or omitted scope: %+v %v", home, err)
	}
	if lists, err := scoped.Lists(); err != nil || len(lists) != 1 || lists[0].ID != first.ID || lists[0].Outstanding != 2 {
		t.Fatalf("Lists: %+v %v", lists, err)
	}
}

func strPtr(v string) *string { return &v }

func TestScopeMembershipOverlapsAndDoesNotOwnTasks(t *testing.T) {
	s, done := svc(t)
	defer done()
	list, _ := s.CreateList("Projects", "")
	outside, _ := s.CreateTask(list.ID, nil, "Outside")
	root, _ := s.CreateTask(list.ID, &outside.ID, "Selected project")
	child, _ := s.CreateTask(list.ID, &root.ID, "Project child")
	first, _ := s.CreateEnvironment("First scope")
	second, _ := s.CreateEnvironment("Second scope")
	if _, err := s.SaveEnvironmentScope(first.ID, EnvironmentScope{Mode: "selected", RootIDs: []string{root.ID}, DefaultListID: list.ID, DefaultParentID: root.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveEnvironmentScope(second.ID, EnvironmentScope{Mode: "selected", ListIDs: []string{list.ID}, RootIDs: []string{root.ID}}); err != nil {
		t.Fatal(err)
	}
	visible, err := s.InEnvironment(first.ID).AllTasks()
	if err != nil || len(visible) != 2 {
		t.Fatalf("project scope: %+v %v", visible, err)
	}
	if visible[0].ID != root.ID || visible[0].ParentID == nil || *visible[0].ParentID != outside.ID {
		t.Fatal("scope rewrote hierarchy")
	}
	all, err := s.InEnvironment(second.ID).AllTasks()
	if err != nil || len(all) != 3 {
		t.Fatalf("overlap duplicated or omitted tasks: %+v %v", all, err)
	}
	roots, err := s.InEnvironment(first.ID).TasksIn(list.ID, nil)
	if err != nil || len(roots) != 1 || roots[0].ID != root.ID {
		t.Fatalf("project not promoted for display: %+v %v", roots, err)
	}
	if err := s.DeleteEnvironment(first.ID, 0); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetTask(child.ID); err != nil || got.Title != child.Title {
		t.Fatalf("membership deletion changed task: %+v %v", got, err)
	}
}

func TestScopeEmptyInvalidAndOptimisticUpdates(t *testing.T) {
	s, done := svc(t)
	defer done()
	s.QuickCapture("Shared task")
	env, _ := s.CreateEnvironment("Empty scope")
	updated, err := s.SaveEnvironmentScope(env.ID, EnvironmentScope{Mode: "selected"})
	if err != nil || updated.Revision != 1 {
		t.Fatalf("scope save: %+v %v", updated, err)
	}
	if rows, err := s.InEnvironment(env.ID).AllTasks(); err != nil || len(rows) != 0 {
		t.Fatalf("empty scope fell back globally: %+v %v", rows, err)
	}
	if _, err := s.SaveEnvironmentScope(env.ID, EnvironmentScope{Mode: "all"}); err == nil {
		t.Fatal("stale scope overwrite accepted")
	}
	if _, err := s.SaveEnvironmentScope("everything", EnvironmentScope{Mode: "selected"}); err == nil {
		t.Fatal("Everything was restricted")
	}
	if _, err := s.SaveEnvironmentScope(env.ID, EnvironmentScope{Mode: "selected", Revision: 1, ListIDs: []string{"nonexistent-uuid"}}); err == nil {
		t.Fatal("invalid membership accepted")
	}
	if _, err := s.SaveEnvironmentScope(env.ID, EnvironmentScope{Mode: "selected", Revision: 1, DefaultListID: "nonexistent-uuid"}); err == nil {
		t.Fatal("invalid destination accepted")
	}
	if rows, err := s.InEnvironment("missing").AllTasks(); err != nil || len(rows) != 0 {
		t.Fatalf("missing environment exposed global tasks: %+v %v", rows, err)
	}
}

func TestScopedCaptureStaysVisibleAndPreservesGlobalEngine(t *testing.T) {
	s, done := svc(t)
	defer done()
	list, _ := s.CreateList("Project list", "")
	parent, _ := s.CreateTask(list.ID, nil, "Parent")
	project, _ := s.CreateTask(list.ID, &parent.ID, "Project")
	env, _ := s.CreateEnvironment("Capture scope")
	scope, err := s.SaveEnvironmentScope(env.ID, EnvironmentScope{Mode: "selected", RootIDs: []string{project.ID}, DefaultListID: list.ID, DefaultParentID: project.ID})
	if err != nil {
		t.Fatal(err)
	}
	scoped := s.InEnvironment(env.ID)
	captured, err := scoped.QuickCapture("Remember this")
	if err != nil || captured.ParentID == nil || *captured.ParentID != project.ID {
		t.Fatalf("capture escaped scope: %+v %v", captured, err)
	}
	if _, err := scoped.CreateTask(list.ID, nil, "Invisible root"); err == nil {
		t.Fatal("out-of-scope root created")
	}
	if _, err := scoped.CreateTask(list.ID, &parent.ID, "Outside child"); err == nil {
		t.Fatal("out-of-scope child created")
	}
	scope.RootIDs = nil
	scope.DefaultListID = ""
	scope.DefaultParentID = ""
	if _, err := s.SaveEnvironmentScope(env.ID, scope); err != nil {
		t.Fatal(err)
	}
	if _, err := scoped.QuickCapture("Do not lose me"); err == nil {
		t.Fatal("capture silently fell back to Inbox")
	}
	if _, err := s.GetTask(captured.ID); err != nil {
		t.Fatal("removing membership deleted captured task")
	}
}

func TestScopeOrphanedCaptureParentFallsBackToList(t *testing.T) {
	s, done := svc(t)
	defer done()
	list, _ := s.CreateList("Capture list", "")
	parent, _ := s.CreateTask(list.ID, nil, "Capture parent")
	env, _ := s.CreateEnvironment("Orphan scope")
	if _, err := s.SaveEnvironmentScope(env.ID, EnvironmentScope{Mode: "selected", ListIDs: []string{list.ID}, DefaultListID: list.ID, DefaultParentID: parent.ID}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteTask(parent.ID); err != nil {
		t.Fatal(err)
	}
	scope, err := s.EnvironmentScope(env.ID)
	if err != nil {
		t.Fatalf("scope unreadable after capture parent deletion: %v", err)
	}
	if scope.DefaultParentID != "" || scope.DefaultListID != list.ID {
		t.Fatalf("orphaned capture parent not dropped: %+v", scope)
	}
	captured, err := s.InEnvironment(env.ID).QuickCapture("Still captured")
	if err != nil || captured.ParentID != nil || captured.ListID != list.ID {
		t.Fatalf("capture blocked by deleted parent: %+v %v", captured, err)
	}
}

func TestScopeOrphanedCaptureListClearsDestination(t *testing.T) {
	s, done := svc(t)
	defer done()
	list, _ := s.CreateList("Doomed list", "")
	env, _ := s.CreateEnvironment("List orphan scope")
	if _, err := s.SaveEnvironmentScope(env.ID, EnvironmentScope{Mode: "selected", ListIDs: []string{list.ID}, DefaultListID: list.ID}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteList(list.ID); err != nil {
		t.Fatal(err)
	}
	scope, err := s.EnvironmentScope(env.ID)
	if err != nil {
		t.Fatalf("scope unreadable after capture list deletion: %v", err)
	}
	if scope.DefaultListID != "" {
		t.Fatalf("orphaned capture list not dropped: %+v", scope)
	}
}
