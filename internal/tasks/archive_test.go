package tasks

import (
	"testing"
)

func boardTasks(t *testing.T, s *Service) []Task {
	t.Helper()
	ms, err := s.Board(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var out []Task
	for _, m := range ms {
		out = append(out, m.Tasks...)
	}
	return out
}

func TestAutoArchiveAfterRetention(t *testing.T) {
	s, done := newSvc(t)
	defer done()
	l := mustList(t, s, "L")
	a := mustTask(t, s, l.ID, nil, "a")

	if err := s.CompleteTask(a.ID); err != nil {
		t.Fatal(err)
	}
	// Inside the window: visible on the board, not in the archive.
	if len(boardTasks(t, s)) != 1 {
		t.Fatal("completed task should sit in Done during retention")
	}
	if arch, _ := s.Archived(); len(arch) != 0 {
		t.Fatal("fresh completion must not be archived")
	}
	// Backdate completion beyond the 48h default window.
	if _, err := s.db.DB().Exec(`UPDATE tasks SET completed_at=? WHERE id=?`, now()-49*3600, a.ID); err != nil {
		t.Fatal(err)
	}
	if len(boardTasks(t, s)) != 0 {
		t.Fatal("expired completion must leave the board")
	}
	arch, err := s.Archived()
	if err != nil {
		t.Fatal(err)
	}
	if len(arch) != 1 || arch[0].ID != a.ID {
		t.Fatalf("archived: %+v", arch)
	}
}

func TestArchivePinBlocksAutoArchive(t *testing.T) {
	s, done := newSvc(t)
	defer done()
	l := mustList(t, s, "L")
	a := mustTask(t, s, l.ID, nil, "a")

	if err := s.CompleteTask(a.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.SetArchivePinned(a.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.DB().Exec(`UPDATE tasks SET completed_at=? WHERE id=?`, now()-100*3600, a.ID); err != nil {
		t.Fatal(err)
	}
	if len(boardTasks(t, s)) != 1 {
		t.Fatal("pinned task must survive the retention window")
	}
	if arch, _ := s.Archived(); len(arch) != 0 {
		t.Fatal("pinned task must not appear in the archive")
	}
	// Unpinning hands it back to the clock — it is already past due.
	if err := s.SetArchivePinned(a.ID, false); err != nil {
		t.Fatal(err)
	}
	if len(boardTasks(t, s)) != 0 {
		t.Fatal("unpinned past-due completion must archive")
	}
}

func TestUnarchiveRestoresPinned(t *testing.T) {
	s, done := newSvc(t)
	defer done()
	l := mustList(t, s, "L")
	a := mustTask(t, s, l.ID, nil, "a")

	if err := s.CompleteTask(a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.DB().Exec(`UPDATE tasks SET completed_at=? WHERE id=?`, now()-100*3600, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.UnarchiveTask(a.ID); err != nil {
		t.Fatal(err)
	}
	// Back on the board, pinned so the expired window cannot reclaim it.
	tasks := boardTasks(t, s)
	if len(tasks) != 1 || !tasks[0].ArchivePinned {
		t.Fatalf("restored task should be pinned on the board: %+v", tasks)
	}
	if det, _ := s.Detail(a.ID); det.Task.ArchivedAt != nil {
		t.Fatal("restore must clear archived_at")
	}
}

func TestArchiveRetentionSettings(t *testing.T) {
	s, done := newSvc(t)
	defer done()
	l := mustList(t, s, "L")
	a := mustTask(t, s, l.ID, nil, "a")
	if err := s.CompleteTask(a.ID); err != nil {
		t.Fatal(err)
	}

	// "never" retains indefinitely.
	if err := s.SetSetting("archive_retention_hours", "-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.DB().Exec(`UPDATE tasks SET completed_at=? WHERE id=?`, now()-1000*3600, a.ID); err != nil {
		t.Fatal(err)
	}
	if len(boardTasks(t, s)) != 1 {
		t.Fatal("retention 'never' must keep completed tasks on the board")
	}
	// "immediately" archives every completion at once.
	if err := s.SetSetting("archive_retention_hours", "0"); err != nil {
		t.Fatal(err)
	}
	if len(boardTasks(t, s)) != 0 {
		t.Fatal("retention 'immediately' must archive all completions")
	}
}

func TestArchiveTaskGuards(t *testing.T) {
	s, done := newSvc(t)
	defer done()
	l := mustList(t, s, "L")
	a := mustTask(t, s, l.ID, nil, "a")

	if err := s.ArchiveTask(a.ID); err == nil {
		t.Fatal("archiving an active task must fail")
	}
	if err := s.CompleteTask(a.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.ArchiveTask(a.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.ArchiveTask(a.ID); err != nil {
		t.Fatal("re-archiving must be idempotent")
	}
	// Pin is meaningless on an active task.
	b := mustTask(t, s, l.ID, nil, "b")
	if err := s.SetArchivePinned(b.ID, true); err == nil {
		t.Fatal("pinning an active task must fail")
	}
}

func TestCompletedSinceCounts(t *testing.T) {
	s, done := newSvc(t)
	defer done()
	l := mustList(t, s, "L")
	a := mustTask(t, s, l.ID, nil, "a")
	b := mustTask(t, s, l.ID, nil, "b")
	if err := s.CompleteTask(a.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteTask(b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.DB().Exec(`UPDATE tasks SET completed_at=? WHERE id=?`, now()-10*24*3600, a.ID); err != nil {
		t.Fatal(err)
	}
	n, err := s.CompletedSince(now() - 7*24*3600)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("completed last week: %d, want 1", n)
	}
}
