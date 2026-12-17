package db

import (
	"testing"
)

// Migration 6 adds profile_game_flags.not_interested on a fresh database, with a default of 0.
func TestMigration6AddsNotInterestedColumn(t *testing.T) {
	paths := testPaths(t)
	conn, err := OpenAndMigrate(paths)
	if err != nil {
		t.Fatalf("OpenAndMigrate() error = %v", err)
	}
	defer conn.Close()

	assertUserVersion(t, conn, latestVersion())
	assertMigration(t, conn, 6)
	assertCount(t, conn, `select count(*) from schema_migrations where version=6 and name='not_interested_flag'`, 1)
	assertCount(t, conn, `select count(*) from pragma_table_info('profile_game_flags') where name='not_interested' and "notnull"=1 and dflt_value='0'`, 1)
}

// A version 5 database with flag rows upgrades to the latest version: existing rows get not_interested=0 and keep
// their other flags, and the upgrade creates no profile_games rows.
func TestMigration6UpgradesVersion5WithRows(t *testing.T) {
	paths := testPaths(t)
	seedDatabaseThrough(t, paths.DB, 5)
	raw := openRawDB(t, paths.DB)
	seedProfilesAndGames(t, raw)
	if _, err := raw.Exec(`INSERT INTO profile_game_flags(profile_id, appid, groupid, missing_achievements_in_dlc, created_at, updated_at)
		VALUES(1, 42, 0, 1, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z'),
		      (2, 42, 0, 0, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	conn, err := OpenAndMigrate(paths)
	if err != nil {
		t.Fatalf("OpenAndMigrate() error = %v", err)
	}
	defer conn.Close()

	assertUserVersion(t, conn, latestVersion())
	assertMigration(t, conn, 6)
	assertCount(t, conn, `select count(*) from profile_game_flags where not_interested=0`, 2)
	assertCount(t, conn, `select missing_achievements_in_dlc from profile_game_flags where profile_id=1 and appid=42 and groupid=0`, 1)
	assertCount(t, conn, `select count(*) from profile_games`, 0)
}

// Running the migration statement again fails (the column exists), so the migration is applied exactly once.
func TestMigration6IsNotRepeatable(t *testing.T) {
	paths := testPaths(t)
	conn, err := OpenAndMigrate(paths)
	if err != nil {
		t.Fatalf("OpenAndMigrate() error = %v", err)
	}
	defer conn.Close()

	if _, err := conn.Exec(notInterestedFlagSQL); err == nil {
		t.Fatal("re-running migration 6 SQL succeeded, want duplicate column error")
	}
}
