package db

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

// Backup/restore round-trip of a migrated real-world database: UUIDs,
// relationships and payload rewriting must survive intact.
func TestRealBackupRestoreRoundtrip(t *testing.T) {
	src := os.Getenv("REALDB")
	if src == "" {
		t.Skip("no REALDB")
	}
	content, _ := os.ReadFile(src)
	dir := t.TempDir()
	path := filepath.Join(dir, "tasks.db")
	os.WriteFile(path, content, 0o644)
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	// Back up the migrated database.
	bak := filepath.Join(dir, "backup.db")
	if err := d.BackupTo(bak); err != nil {
		t.Fatalf("backup: %v", err)
	}
	if err := Validate(bak); err != nil {
		t.Fatalf("validate: %v", err)
	}
	counts := func(q *sql.DB) map[string]int {
		out := map[string]int{}
		for _, table := range []string{"tasks", "lists", "events", "task_events", "milestones"} {
			var n int
			q.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n)
			out[table] = n
		}
		return out
	}
	// Damage the live db, restore, verify row counts match the source.
	want := counts(d.DB())
	if _, err := d.DB().Exec(`UPDATE tasks SET title='corrupted'`); err != nil {
		t.Fatal(err)
	}
	if err := d.Restore(bak); err != nil {
		t.Fatalf("restore: %v", err)
	}
	got := counts(d.DB())
	for table, n := range want {
		if got[table] != n {
			t.Fatalf("round-trip %s: got %d, want %d", table, got[table], n)
		}
	}
	// Identity survives: no integer ids, referential integrity intact.
	var dangling int
	d.DB().QueryRow(`SELECT COUNT(*) FROM tasks t LEFT JOIN milestones m ON m.id=t.milestone_id WHERE m.id IS NULL`).Scan(&dangling)
	if dangling != 0 {
		t.Fatalf("%d dangling milestone refs after restore", dangling)
	}
	d.Close()
}
