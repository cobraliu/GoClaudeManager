package config

import (
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

func TestSchedulePresetsPerUser(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE configs (key TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	c := New(db)

	if got := c.SchedulePresets("alice"); len(got) != len(DefaultSchedulePresets) {
		t.Fatalf("unsaved user should get defaults, got %v", got)
	}
	mine := []SchedulePreset{{Label: "x", Command: "继续", DelaySeconds: 60, LoopSeconds: 0}}
	if err := c.SetSchedulePresets("alice", mine); err != nil {
		t.Fatal(err)
	}
	if got := c.SchedulePresets("alice"); len(got) != 1 || got[0].Command != "继续" {
		t.Fatalf("alice = %v", got)
	}
	if got := c.SchedulePresets("bob"); len(got) != len(DefaultSchedulePresets) {
		t.Fatalf("bob should be unaffected, got %v", got)
	}
	if err := c.SetSchedulePresets("bob", nil); err != nil {
		t.Fatal(err)
	}
	if got := c.SchedulePresets("bob"); got == nil || len(got) != 0 {
		t.Fatalf("explicit empty list should stay empty, got %v", got)
	}
}
