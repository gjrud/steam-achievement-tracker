package db

import (
	"database/sql"
	"slices"
	"testing"
)

// seedDatabaseThrough writes a database whose schema is migrated through version, using the real migrations and
// applyMigration, the same code path the app uses. It has the schema and bookkeeping but no rows. The file is closed
// before OpenAndMigrate runs.
func seedDatabaseThrough(t *testing.T, path string, version int) {
	t.Helper()
	raw := openRawDB(t, path)
	tx, err := raw.Begin()
	if err != nil {
		t.Fatalf("begin v%d seed: %v", version, err)
	}
	defer tx.Rollback()
	if err := ensureMigrationsTable(tx); err != nil {
		t.Fatalf("create schema_migrations: %v", err)
	}
	for _, m := range migrations {
		if m.version > version {
			continue
		}
		if err := applyMigration(tx, m); err != nil {
			t.Fatalf("seed v%d at migration %d: %v", version, m.version, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit v%d seed: %v", version, err)
	}
	assertUserVersion(t, raw, version)
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
}

var unownedDLCSetsColumns = []string{
	"profile_id", "appid", "groupid", "dlcappid", "name", "sort_order", "total_achievements", "global_avg_percent", "updated_at",
}

// Migration 5 creates profile_unowned_dlc_sets with its key and both indexes on a fresh database.
func TestMigration5CreatesUnownedDLCSetsTable(t *testing.T) {
	paths := testPaths(t)
	conn, err := OpenAndMigrate(paths)
	if err != nil {
		t.Fatalf("OpenAndMigrate() error = %v", err)
	}
	defer conn.Close()

	assertMigration(t, conn, 5)
	assertCount(t, conn, `select count(*) from schema_migrations where version=5 and name='unowned_dlc_sets'`, 1)
	assertColumns(t, conn, "profile_unowned_dlc_sets", unownedDLCSetsColumns)
	assertCount(t, conn, `select count(*) from profile_unowned_dlc_sets`, 0)
	assertIndexes(t, conn, "profile_unowned_dlc_sets", []string{"idx_profile_unowned_dlc_sets_appid", "idx_profile_unowned_dlc_sets_dlcappid"})
	assertCount(t, conn, `select count(*) from pragma_table_info('profile_unowned_dlc_sets') where pk>0`, 3)
}

// A version 4 database with data upgrades to the latest version: the new table is empty, the existing rows are kept,
// and the upgrade creates no profile_games or game_snapshots rows.
func TestMigration5UpgradesVersion4WithRows(t *testing.T) {
	paths := testPaths(t)
	seedDatabaseThrough(t, paths.DB, 4)
	raw := openRawDB(t, paths.DB)
	seedProfilesAndGames(t, raw)
	if _, err := raw.Exec(`INSERT INTO profile_games(profile_id, appid, groupid, total_achievements, unlocked_achievements) VALUES(1, 42, 0, 10, 4)`); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO game_snapshots(profile_id, appid, groupid, total_achievements, unlocked_achievements, completion_percent, is_completed, synced_at)
		VALUES(1, 42, 0, 10, 4, 40, 0, '2026-01-01T00:00:00Z')`); err != nil {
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
	assertMigration(t, conn, 5)
	assertColumns(t, conn, "profile_unowned_dlc_sets", unownedDLCSetsColumns)
	assertCount(t, conn, `select count(*) from profile_unowned_dlc_sets`, 0)
	assertCount(t, conn, `select count(*) from profile_games`, 1)
	assertCount(t, conn, `select count(*) from game_snapshots`, 1)
	assertCount(t, conn, `select unlocked_achievements from profile_games where profile_id=1 and appid=42`, 4)

	// The table takes rows and enforces its key (profile and app must exist).
	if _, err := conn.Exec(`INSERT INTO profile_unowned_dlc_sets(profile_id, appid, groupid, dlcappid, name, total_achievements, updated_at)
		VALUES(1, 43, 1, 9043, 'Pack', 5, '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatalf("insert listed set: %v", err)
	}
	assertCount(t, conn, `select count(*) from profile_games`, 1)
	assertCount(t, conn, `select count(*) from game_snapshots`, 1)
	if _, err := conn.Exec(`INSERT INTO profile_unowned_dlc_sets(profile_id, appid, groupid, dlcappid, name, total_achievements, updated_at)
		VALUES(1, 43, 1, 9043, 'Duplicate', 5, '2026-01-01T00:00:00Z')`); err == nil {
		t.Fatal("duplicate (profile, app, group) accepted, want primary key violation")
	}
}

// Running the migration statements again changes nothing (IF NOT EXISTS), so a repeated apply is harmless.
func TestMigration5IsIdempotent(t *testing.T) {
	paths := testPaths(t)
	conn, err := OpenAndMigrate(paths)
	if err != nil {
		t.Fatalf("OpenAndMigrate() error = %v", err)
	}
	defer conn.Close()

	if _, err := conn.Exec(unownedDLCSetsSQL); err != nil {
		t.Fatalf("re-running migration 5 SQL: %v", err)
	}
	assertColumns(t, conn, "profile_unowned_dlc_sets", unownedDLCSetsColumns)
	assertIndexes(t, conn, "profile_unowned_dlc_sets", []string{"idx_profile_unowned_dlc_sets_appid", "idx_profile_unowned_dlc_sets_dlcappid"})
}

// assertIndexes checks that each named index exists on table.
func assertIndexes(t *testing.T, conn *sql.DB, table string, want []string) {
	t.Helper()
	rows, err := conn.Query(`select name from pragma_index_list(?)`, table)
	if err != nil {
		t.Fatalf("index list of %s: %v", table, err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		got = append(got, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, name := range want {
		if !slices.Contains(got, name) {
			t.Fatalf("indexes of %s = %v, want %s among them", table, got, name)
		}
	}
}
