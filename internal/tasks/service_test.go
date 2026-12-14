package tasks

import (
	"errors"
	"path/filepath"
	"testing"

	"thoughtcompass/internal/db"
)

func newSvc(t *testing.T) (*Service, func()) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tasks.db")
	d, err := db.Open(path)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	return NewService(d), func() { d.Close() }
}

func mustList(t *testing.T, s *Service, name string) List {
	t.Helper()
	l, err := s.CreateList(name, "")
	if err != nil {
		t.Fatalf("create list: %v", err)
	}
	return l
}

func mustTask(t *testing.T, s *Service, listID string, parent *string, title string) Task {
	t.Helper()
	tk, err := s.CreateTask(listID, parent, title)
	if err != nil {
		t.Fatalf("create task %q: %v", title, err)
	}
	return tk
}

func completed(t *testing.T, s *Service, id string) bool {
	t.Helper()
	tk, err := s.GetTask(id)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	return tk.CompletedAt != nil
}

func ptr(v string) *string { return &v }

func TestCreateListAndTasks(t *testing.T) {
	s, done := newSvc(t)
	defer done()

	l := mustList(t, s, "Administration")
	top := mustTask(t, s, l.ID, nil, "Donor management")
	child := mustTask(t, s, l.ID, ptr(top.ID), "Write thank-you letters")
	mustTask(t, s, l.ID, ptr(child.ID), "Grandchild")

	kids, err := s.TasksIn(l.ID, ptr(top.ID))
	if err != nil || len(kids) != 1 || kids[0].ID != child.ID {
		t.Fatalf("children: %v %+v", err, kids)
	}
	if kids[0].ChildCount != 1 {
		t.Fatalf("child count = %d", kids[0].ChildCount)
	}
}

func TestCannotCompleteParentWithOpenChildren(t *testing.T) {
	s, done := newSvc(t)
	defer done()
	l := mustList(t, s, "L")
	p := mustTask(t, s, l.ID, nil, "parent")
	mustTask(t, s, l.ID, ptr(p.ID), "child")

	if err := s.CompleteTask(p.ID); !errors.Is(err, ErrHasOpenChildren) {
		t.Fatalf("want ErrHasOpenChildren, got %v", err)
	}
}

func TestCascadeCompletionDeep(t *testing.T) {
	s, done := newSvc(t)
	defer done()
	l := mustList(t, s, "L")
	// a -> b -> c -> d (4 levels); a also has leaf a2.
	a := mustTask(t, s, l.ID, nil, "a")
	a2 := mustTask(t, s, l.ID, ptr(a.ID), "a2")
	b := mustTask(t, s, l.ID, ptr(a.ID), "b")
	c := mustTask(t, s, l.ID, ptr(b.ID), "c")
	d := mustTask(t, s, l.ID, ptr(c.ID), "d")

	if err := s.CompleteTask(d.ID); err != nil {
		t.Fatal(err)
	}
	if !completed(t, s, c.ID) || !completed(t, s, b.ID) {
		t.Fatal("c and b should be complete")
	}
	if completed(t, s, a.ID) {
		t.Fatal("a must stay open: a2 incomplete")
	}
	if err := s.CompleteTask(a2.ID); err != nil {
		t.Fatal(err)
	}
	if !completed(t, s, a.ID) {
		t.Fatal("a should auto-complete")
	}
}

func TestReopenCascadesToAncestors(t *testing.T) {
	s, done := newSvc(t)
	defer done()
	l := mustList(t, s, "L")
	a := mustTask(t, s, l.ID, nil, "a")
	b := mustTask(t, s, l.ID, ptr(a.ID), "b")
	c := mustTask(t, s, l.ID, ptr(b.ID), "c")

	if err := s.CompleteTask(c.ID); err != nil {
		t.Fatal(err)
	}
	if !completed(t, s, a.ID) {
		t.Fatal("all should be complete")
	}
	if err := s.ReopenTask(c.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{a.ID, b.ID, c.ID} {
		if completed(t, s, id) {
			t.Fatalf("task %q still completed", id)
		}
	}
}

func TestAddChildReopensCompletedParent(t *testing.T) {
	s, done := newSvc(t)
	defer done()
	l := mustList(t, s, "L")
	p := mustTask(t, s, l.ID, nil, "p")
	gp := mustTask(t, s, l.ID, nil, "gp") // grandparent? build p under gp
	_ = gp

	c := mustTask(t, s, l.ID, ptr(p.ID), "c")
	if err := s.CompleteTask(c.ID); err != nil {
		t.Fatal(err)
	}
	if !completed(t, s, p.ID) {
		t.Fatal("p should be complete")
	}
	mustTask(t, s, l.ID, ptr(p.ID), "new child")
	if completed(t, s, p.ID) {
		t.Fatal("adding a child must reopen p")
	}
}

func TestLeafComplete(t *testing.T) {
	s, done := newSvc(t)
	defer done()
	l := mustList(t, s, "L")
	leaf := mustTask(t, s, l.ID, nil, "leaf")
	if err := s.CompleteTask(leaf.ID); err != nil {
		t.Fatal(err)
	}
	if !completed(t, s, leaf.ID) {
		t.Fatal("leaf not completed")
	}
}

func TestArchiveRootsAndRestore(t *testing.T) {
	s, done := newSvc(t)
	defer done()
	l := mustList(t, s, "L")
	a := mustTask(t, s, l.ID, nil, "a")
	b := mustTask(t, s, l.ID, ptr(a.ID), "b")

	if err := s.CompleteTask(b.ID); err != nil {
		t.Fatal(err)
	}
	// Fresh completions are not archived yet — they sit in Done for the
	// retention window.
	roots, err := s.Archived()
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) != 0 {
		t.Fatalf("archive roots before archival: %+v", roots)
	}
	// Archiving the parent nests b under it as a single root.
	if err := s.ArchiveTask(a.ID); err != nil {
		t.Fatal(err)
	}
	roots, err = s.Archived()
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) != 1 || roots[0].ID != a.ID {
		t.Fatalf("archive roots: %+v", roots)
	}
	// Active view must be empty.
	act, _ := s.TasksIn(l.ID, nil)
	if len(act) != 0 {
		t.Fatalf("active tasks: %+v", act)
	}
	// Restore b: both a and b reopen.
	if err := s.ReopenTask(b.ID); err != nil {
		t.Fatal(err)
	}
	if completed(t, s, a.ID) || completed(t, s, b.ID) {
		t.Fatal("restore failed")
	}
	// Reopening cleared the archive state too.
	det, err := s.Detail(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if det.Task.ArchivedAt != nil || det.Task.ArchivePinned {
		t.Fatal("reopen must clear archive state")
	}
}

func TestMoveTaskPreservesDescendantsAndPreventsCycles(t *testing.T) {
	s, done := newSvc(t)
	defer done()
	l := mustList(t, s, "L")
	l2 := mustList(t, s, "L2")
	a := mustTask(t, s, l.ID, nil, "a")
	b := mustTask(t, s, l.ID, ptr(a.ID), "b")
	c := mustTask(t, s, l.ID, ptr(b.ID), "c")

	// Cycle: move a under its own descendant c.
	if err := s.MoveTask(a.ID, l.ID, ptr(c.ID), 0); !errors.Is(err, ErrCircular) {
		t.Fatalf("want ErrCircular, got %v", err)
	}
	// Move a (with b,c) to l2 top level.
	if err := s.MoveTask(a.ID, l2.ID, nil, 0); err != nil {
		t.Fatal(err)
	}
	b2, _ := s.GetTask(b.ID)
	c2, _ := s.GetTask(c.ID)
	if b2.ListID != l2.ID || c2.ListID != l2.ID {
		t.Fatal("descendants did not follow to new list")
	}
	tops, _ := s.TasksIn(l2.ID, nil)
	if len(tops) != 1 || tops[0].ID != a.ID {
		t.Fatalf("l2 top: %+v", tops)
	}
}

func TestReorderPersists(t *testing.T) {
	s, done := newSvc(t)
	defer done()
	l := mustList(t, s, "L")
	t1 := mustTask(t, s, l.ID, nil, "t1")
	t2 := mustTask(t, s, l.ID, nil, "t2")
	t3 := mustTask(t, s, l.ID, nil, "t3")

	if err := s.ReorderTasks(l.ID, nil, []string{t3.ID, t1.ID, t2.ID}); err != nil {
		t.Fatal(err)
	}
	tops, _ := s.TasksIn(l.ID, nil)
	want := []string{t3.ID, t1.ID, t2.ID}
	for i, tk := range tops {
		if tk.ID != want[i] {
			t.Fatalf("order = %+v", tops)
		}
	}
	// Reject ids that don't belong to the scope.
	child := mustTask(t, s, l.ID, ptr(t3.ID), "kid")
	if err := s.ReorderTasks(l.ID, nil, []string{child.ID}); err == nil {
		t.Fatal("expected scope error")
	}
}

func TestMoveIndexOrdering(t *testing.T) {
	s, done := newSvc(t)
	defer done()
	l := mustList(t, s, "L")
	t1 := mustTask(t, s, l.ID, nil, "t1")
	t2 := mustTask(t, s, l.ID, nil, "t2")
	t3 := mustTask(t, s, l.ID, nil, "t3")

	// Move t3 to front.
	if err := s.MoveTask(t3.ID, l.ID, nil, 0); err != nil {
		t.Fatal(err)
	}
	tops, _ := s.TasksIn(l.ID, nil)
	if tops[0].ID != t3.ID || tops[1].ID != t1.ID || tops[2].ID != t2.ID {
		t.Fatalf("order: %+v", tops)
	}
	// Move t1 under t2 at index 0.
	if err := s.MoveTask(t1.ID, l.ID, ptr(t2.ID), 0); err != nil {
		t.Fatal(err)
	}
	kids, _ := s.TasksIn(l.ID, ptr(t2.ID))
	if len(kids) != 1 || kids[0].ID != t1.ID {
		t.Fatalf("kids: %+v", kids)
	}
}

func TestDeleteListAndTask(t *testing.T) {
	s, done := newSvc(t)
	defer done()
	l := mustList(t, s, "L")
	p := mustTask(t, s, l.ID, nil, "p")
	mustTask(t, s, l.ID, ptr(p.ID), "c")
	if err := s.DeleteTask(p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetTask(p.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want not found, got %v", err)
	}
	if err := s.DeleteList(l.ID); err != nil {
		t.Fatal(err)
	}
	lists, _ := s.Lists()
	for _, ls := range lists {
		if ls.ID == l.ID {
			t.Fatal("list not deleted")
		}
	}
}

func TestSearchAcrossLevels(t *testing.T) {
	s, done := newSvc(t)
	defer done()
	l := mustList(t, s, "Admin")
	p := mustTask(t, s, l.ID, nil, "Donor management")
	mustTask(t, s, l.ID, ptr(p.ID), "Write thank-you letters")

	res, err := s.Search("thank-you")
	if err != nil || len(res) != 1 {
		t.Fatalf("search: %v %+v", err, res)
	}
	if res[0].ListName != "Admin" || len(res[0].Breadcrumb) != 1 ||
		res[0].Breadcrumb[0].Title != "Donor management" {
		t.Fatalf("result: %+v", res[0])
	}
}

func TestSearchBreadcrumbOrder(t *testing.T) {
	s, done := newSvc(t)
	defer done()
	l := mustList(t, s, "L")
	root := mustTask(t, s, l.ID, nil, "Root")
	mid := mustTask(t, s, l.ID, ptr(root.ID), "Mid")
	mustTask(t, s, l.ID, ptr(mid.ID), "leaf-target")

	res, err := s.Search("leaf-target")
	if err != nil || len(res) != 1 {
		t.Fatalf("search: %v %+v", err, res)
	}
	bc := res[0].Breadcrumb
	if len(bc) != 2 || bc[0].ID != root.ID || bc[1].ID != mid.ID {
		t.Fatalf("breadcrumb root->parent order wrong: %+v", bc)
	}

	// Deleting mid tombstones the whole subtree (DeleteTask cascades), so the
	// leaf disappears from search entirely — live hits can't have deleted
	// ancestors.
	if err := s.DeleteTask(mid.ID); err != nil {
		t.Fatal(err)
	}
	res, err = s.Search("leaf-target")
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 0 {
		t.Fatalf("deleted subtree still searchable: %+v", res)
	}
}

func TestDueOnOrBefore(t *testing.T) {
	s, done := newSvc(t)
	defer done()
	l := mustList(t, s, "L")
	tk := mustTask(t, s, l.ID, nil, "due")
	past := "2000-01-01"
	future := "2999-01-01"
	if err := s.UpdateTask(tk.ID, "due", "", &past, PriorityNormal); err != nil {
		t.Fatal(err)
	}
	tk2 := mustTask(t, s, l.ID, nil, "future")
	if err := s.UpdateTask(tk2.ID, "future", "", &future, PriorityNormal); err != nil {
		t.Fatal(err)
	}
	over, err := s.DueOnOrBefore("2026-12-05", true)
	if err != nil || len(over) != 1 || over[0].ID != tk.ID {
		t.Fatalf("overdue: %v %+v", err, over)
	}
	due, err := s.DueOnOrBefore("2026-12-05", false)
	if err != nil || len(due) != 1 {
		t.Fatalf("due <= today: %v %+v", err, due)
	}
	// Completed tasks must not appear.
	s.CompleteTask(tk.ID)
	over, _ = s.DueOnOrBefore("2026-12-05", true)
	if len(over) != 0 {
		t.Fatalf("completed task leaked into overdue")
	}
}

func TestPersistenceAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tasks.db")
	d, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewService(d)
	l := mustList(t, s, "Persistent")
	mustTask(t, s, l.ID, nil, "survives")
	d.Close()

	d2, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	s2 := NewService(d2)
	lists, _ := s2.Lists()
	if len(lists) != 1 || lists[0].Outstanding != 1 {
		t.Fatalf("after reopen: %+v", lists)
	}
}

func TestMoveToCompletedParentReopens(t *testing.T) {
	s, done := newSvc(t)
	defer done()
	l := mustList(t, s, "L")
	p := mustTask(t, s, l.ID, nil, "p")
	c := mustTask(t, s, l.ID, ptr(p.ID), "c")
	s.CompleteTask(c.ID)
	if !completed(t, s, p.ID) {
		t.Fatal("p should be complete")
	}
	// Move active task x under completed p → p reopens.
	x := mustTask(t, s, l.ID, nil, "x")
	if err := s.MoveTask(x.ID, l.ID, ptr(p.ID), 1); err != nil {
		t.Fatal(err)
	}
	if completed(t, s, p.ID) {
		t.Fatal("p must reopen when an active child moves in")
	}
}
