package tasks

import (
	"testing"
)

// Tombstone completeness: deletions of milestones, dependency links,
// workspaces and scope configuration must be soft — the row stays in the
// table stamped with deleted_at, invisible to every query, so that future
// sync can propagate the deletion.

func TestDependencyTombstoneResurrect(t *testing.T) {
	s, done := newSvc(t)
	defer done()

	l := mustList(t, s, "L")
	a := mustTask(t, s, l.ID, nil, "first")
	b := mustTask(t, s, l.ID, nil, "then")

	if err := s.AddDependency(b.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveDependency(b.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	// The edge is gone from query results...
	deps, err := s.Dependencies(b.ID)
	if err != nil || len(deps) != 0 {
		t.Fatalf("expected no deps after removal, got %v %v", len(deps), err)
	}
	// ...but the row survives as a tombstone.
	var stamped int
	if err := s.db.DB().QueryRow(`SELECT COUNT(*) FROM task_deps WHERE deleted_at IS NOT NULL`).Scan(&stamped); err != nil || stamped != 1 {
		t.Fatalf("expected one tombstoned dep row, got %v %v", stamped, err)
	}
	// Re-adding resurrects the same row rather than colliding on the key.
	if err := s.AddDependency(b.ID, a.ID); err != nil {
		t.Fatalf("re-add after removal failed: %v", err)
	}
	deps, _ = s.Dependencies(b.ID)
	if len(deps) != 1 {
		t.Fatalf("expected resurrected dep, got %v", len(deps))
	}
	var live int
	if err := s.db.DB().QueryRow(`SELECT COUNT(*) FROM task_deps WHERE deleted_at IS NULL`).Scan(&live); err != nil || live != 1 {
		t.Fatalf("expected exactly one live dep row (no duplicates), got %v", live)
	}
}

func TestDependencyCycleIgnoresTombstones(t *testing.T) {
	s, done := newSvc(t)
	defer done()

	l := mustList(t, s, "L")
	a := mustTask(t, s, l.ID, nil, "first")
	b := mustTask(t, s, l.ID, nil, "then")

	if err := s.AddDependency(b.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveDependency(b.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	// With b→a tombstoned, a→b no longer closes a cycle.
	if err := s.AddDependency(a.ID, b.ID); err != nil {
		t.Fatalf("tombstoned edge caused false cycle detection: %v", err)
	}
}

func TestMilestoneTombstone(t *testing.T) {
	s, done := newSvc(t)
	defer done()

	ms, err := s.Milestones()
	if err != nil {
		t.Fatal(err)
	}
	before := len(ms)
	victim := ms[0]

	l := mustList(t, s, "L")
	task := mustTask(t, s, l.ID, nil, "in victim column")
	if err := s.SetMilestone(task.ID, victim.ID); err != nil {
		t.Fatal(err)
	}

	if err := s.DeleteMilestone(victim.ID); err != nil {
		t.Fatal(err)
	}

	// Invisible in listings, count drops by one.
	msAfter, _ := s.Milestones()
	if len(msAfter) != before-1 {
		t.Fatalf("expected %d milestones after delete, got %d", before-1, len(msAfter))
	}
	for _, m := range msAfter {
		if m.ID == victim.ID {
			t.Fatal("tombstoned milestone still listed")
		}
	}
	// Row survives as a tombstone.
	var stamped int
	if err := s.db.DB().QueryRow(`SELECT COUNT(*) FROM milestones WHERE id=? AND deleted_at IS NOT NULL`, victim.ID).Scan(&stamped); err != nil || stamped != 1 {
		t.Fatalf("expected tombstoned milestone row, got %v %v", stamped, err)
	}
	// Its tasks were merged into a remaining column, not orphaned.
	d, err := s.Detail(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if d.Task.MilestoneID == victim.ID {
		t.Fatal("task still points at the tombstoned milestone")
	}
	// A fresh column can reuse the name — tombstones reserve nothing.
	if _, err := s.CreateMilestone(victim.Name, false); err != nil {
		t.Fatalf("name reuse after delete failed: %v", err)
	}
}

func TestEnvironmentTombstone(t *testing.T) {
	s, done := newSvc(t)
	defer done()

	env, err := s.CreateEnvironment("Workshop X")
	if err != nil {
		t.Fatal(err)
	}
	envs, err := s.Environments()
	if err != nil {
		t.Fatal(err)
	}
	var revision int64
	for _, e := range envs {
		if e.ID == env.ID {
			revision = e.Revision
		}
	}
	if err := s.DeleteEnvironment(env.ID, revision); err != nil {
		t.Fatal(err)
	}
	// Gone from listings.
	envsAfter, _ := s.Environments()
	for _, e := range envsAfter {
		if e.ID == env.ID {
			t.Fatal("tombstoned environment still listed")
		}
	}
	// Row survives as a tombstone.
	var stamped int
	if err := s.db.DB().QueryRow(`SELECT COUNT(*) FROM workspaces WHERE id=? AND deleted_at IS NOT NULL`, env.ID).Scan(&stamped); err != nil || stamped != 1 {
		t.Fatalf("expected tombstoned workspace row, got %v %v", stamped, err)
	}
	// The name is free again (partial unique index).
	if _, err := s.CreateEnvironment("Workshop X"); err != nil {
		t.Fatalf("name reuse after environment delete failed: %v", err)
	}
}

func TestScopeRewritePreservesLinks(t *testing.T) {
	s, done := newSvc(t)
	defer done()

	env, err := s.CreateEnvironment("Scoped")
	if err != nil {
		t.Fatal(err)
	}
	l1 := mustList(t, s, "one")
	l2 := mustList(t, s, "two")

	scope, err := s.EnvironmentScope(env.ID)
	if err != nil {
		t.Fatal(err)
	}
	scope.Mode = "selected"
	scope.ListIDs = []string{l1.ID, l2.ID}
	if _, err := s.SaveEnvironmentScope(env.ID, scope); err != nil {
		t.Fatal(err)
	}
	// Rewrite keeping l1, dropping l2.
	scope2, _ := s.EnvironmentScope(env.ID)
	scope2.ListIDs = []string{l1.ID}
	if _, err := s.SaveEnvironmentScope(env.ID, scope2); err != nil {
		t.Fatal(err)
	}
	// Final state: only l1 live; l2 survives as tombstone.
	var liveList, tombList string
	if err := s.db.DB().QueryRow(`SELECT list_id FROM workspace_lists WHERE workspace_id=? AND deleted_at IS NULL`, env.ID).Scan(&liveList); err != nil {
		t.Fatalf("expected exactly one live link: %v", err)
	}
	if liveList != l1.ID {
		t.Fatalf("wrong link survived: %v", liveList)
	}
	if err := s.db.DB().QueryRow(`SELECT list_id FROM workspace_lists WHERE workspace_id=? AND deleted_at IS NOT NULL`, env.ID).Scan(&tombList); err != nil {
		t.Fatalf("expected one tombstoned link: %v", err)
	}
	if tombList != l2.ID {
		t.Fatalf("wrong link tombstoned: %v", tombList)
	}
	// Re-adding l2 resurrects rather than colliding.
	scope3, _ := s.EnvironmentScope(env.ID)
	scope3.ListIDs = []string{l1.ID, l2.ID}
	if _, err := s.SaveEnvironmentScope(env.ID, scope3); err != nil {
		t.Fatal(err)
	}
	var liveCount int
	if err := s.db.DB().QueryRow(`SELECT COUNT(*) FROM workspace_lists WHERE workspace_id=? AND deleted_at IS NULL`, env.ID).Scan(&liveCount); err != nil || liveCount != 2 {
		t.Fatalf("expected two live links after resurrection, got %v %v", liveCount, err)
	}
}

func TestMigration15ColumnsExist(t *testing.T) {
	s, done := newSvc(t)
	defer done()
	// newSvc migrates a fresh database through the whole chain — reaching
	// this point already proves migration 15 applies cleanly. Assert the
	// columns it creates actually exist.
	for _, table := range []string{"milestones", "task_deps", "workspaces", "workspace_lists", "workspace_roots"} {
		var n int
		if err := s.db.DB().QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name='deleted_at'`, table).Scan(&n); err != nil || n != 1 {
			t.Fatalf("%s missing deleted_at column (n=%v err=%v)", table, n, err)
		}
	}
}
