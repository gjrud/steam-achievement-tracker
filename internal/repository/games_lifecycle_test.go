package repository

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"
)

// ToggleMissingAchievementsInDLC writes the flag and its tags in one transaction. When the tag write fails, the flag
// must not stay toggled.
func TestToggleMissingAchievementsInDLCIsAtomic(t *testing.T) {
	repo, path := testRepositoryPath(t)
	profile, err := repo.SaveProfile("11111111111111111", "User One", "")
	if err != nil {
		t.Fatal(err)
	}
	seedGameSync(t, repo, profile.ID, 10)

	db, err := sql.Open("sqlite3", fmt.Sprintf("file:%s?_busy_timeout=5000", path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`create trigger block_tag_insert before insert on profile_game_tags begin select raise(abort, 'tags blocked'); end`); err != nil {
		t.Fatal(err)
	}

	if err := repo.ToggleMissingAchievementsInDLC(profile.ID, 10, 0); err == nil {
		t.Fatal("err = nil, want the blocked tag write to fail the toggle")
	}
	var flag int
	err = db.QueryRow(`select missing_achievements_in_dlc from profile_game_flags where profile_id=? and appid=? and groupid=?`, profile.ID, 10, 0).Scan(&flag)
	if !errors.Is(err, sql.ErrNoRows) && (err != nil || flag != 0) {
		t.Fatalf("flag = %d (err %v), want no toggled flag after the failed toggle", flag, err)
	}

	if _, err := db.Exec(`drop trigger block_tag_insert`); err != nil {
		t.Fatal(err)
	}
	if err := repo.ToggleMissingAchievementsInDLC(profile.ID, 10, 0); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`select missing_achievements_in_dlc from profile_game_flags where profile_id=? and appid=? and groupid=?`, profile.ID, 10, 0).Scan(&flag); err != nil || flag != 1 {
		t.Fatalf("flag = %d (err %v), want 1 after a working toggle", flag, err)
	}
}

// HasStoredAchievementData is true only for achievement data of this profile's app: a group other than 0, an entry
// with achievements, or the shared game row marked as having achievements. A placeholder entry does not count.
func TestHasStoredAchievementData(t *testing.T) {
	repo, path := testRepositoryPath(t)
	profile, err := repo.SaveProfile("11111111111111111", "User One", "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := repo.SaveProfile("22222222222222222", "User Two", "")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", fmt.Sprintf("file:%s?_busy_timeout=5000", path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	requireStored := func(name string, want bool) {
		t.Helper()
		got, err := repo.HasStoredAchievementData(profile.ID, 10)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("%s: HasStoredAchievementData = %v, want %v", name, got, want)
		}
	}

	requireStored("no rows", false)

	// A warning on an app with no entry writes a group-0 placeholder with no achievements: no data.
	if err := repo.SaveGameWarning(profile.ID, GameRecord{AppID: 10, Name: "Game"}, "warning"); err != nil {
		t.Fatal(err)
	}
	requireStored("placeholder only", false)

	if _, err := db.Exec(`update profile_games set total_achievements=0 where profile_id=? and appid=?`, profile.ID, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`update games set has_achievements=1 where appid=10`); err != nil {
		t.Fatal(err)
	}
	requireStored("game row marked with achievements", true)

	if _, err := db.Exec(`update games set has_achievements=0 where appid=10`); err != nil {
		t.Fatal(err)
	}
	requireStored("cleared game marker, no entry achievements", false)

	// An extra set (groupid<>0) is data even when nothing else is.
	if _, err := db.Exec(`insert into profile_games(profile_id, appid, groupid, total_achievements, unlocked_achievements, last_synced_at) values(?,?,1,1,0,'2026-01-01T00:00:00Z')`, profile.ID, 10); err != nil {
		t.Fatal(err)
	}
	requireStored("extra set only", true)

	// Another profile's data does not count for this profile, unless the shared game row says the app has achievements.
	if _, err := db.Exec(`delete from profile_games where profile_id=?`, profile.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`insert into profile_games(profile_id, appid, groupid, total_achievements, unlocked_achievements, last_synced_at) values(?,?,1,1,0,'2026-01-01T00:00:00Z')`, other.ID, 10); err != nil {
		t.Fatal(err)
	}
	requireStored("other profile's extra set only", false)
}

// HasSyncedEntries reads game_snapshots, so it is true once SaveGameSync has written a snapshot for the profile's app
// and stays true after the entries are pruned. A placeholder row from SaveGameWarning writes no snapshot, and another
// profile's snapshots do not count.
func TestHasSyncedEntries(t *testing.T) {
	repo, _ := testRepositoryPath(t)
	profile, err := repo.SaveProfile("11111111111111111", "User One", "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := repo.SaveProfile("22222222222222222", "User Two", "")
	if err != nil {
		t.Fatal(err)
	}
	requireSynced := func(name string, profileID int64, want bool) {
		t.Helper()
		got, err := repo.HasSyncedEntries(profileID, 10)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("%s: HasSyncedEntries = %v, want %v", name, got, want)
		}
	}

	requireSynced("no rows", profile.ID, false)

	if err := repo.SaveGameWarning(profile.ID, GameRecord{AppID: 10, Name: "Game"}, "Steam 503"); err != nil {
		t.Fatal(err)
	}
	requireSynced("placeholder only", profile.ID, false)

	update := GameSyncUpdate{
		ProfileID: profile.ID, AppID: 10, Name: "Game", HasAchievements: true, AchievementStatus: "ok",
		SyncedAt: "2026-01-01T00:00:00Z",
		Sets:     []SetSyncUpdate{{GroupID: 0, TotalAchievements: 1}},
	}
	if err := repo.SaveGameSync(update); err != nil {
		t.Fatal(err)
	}
	requireSynced("after SaveGameSync", profile.ID, true)
	requireSynced("other profile, same app", other.ID, false)

	// A sync with no eligible set prunes every profile_games row of the app; the snapshots stay, so the game still
	// counts as scanned.
	update.Sets = nil
	if err := repo.SaveGameSync(update); err != nil {
		t.Fatal(err)
	}
	if state, err := repo.ProfileGame(profile.ID, 10, 0); err != nil || state.Exists {
		t.Fatalf("entry after empty sync = %#v, %v, want pruned", state, err)
	}
	requireSynced("all entries pruned", profile.ID, true)
}

// ProfileGame fills HasHistory for an entry without a profile_games row when a snapshot exists for it: the set was
// seen before and then pruned. A set never seen, and an existing row, leave it false.
func TestProfileGameHasHistory(t *testing.T) {
	repo, _ := testRepositoryPath(t)
	profile, err := repo.SaveProfile("11111111111111111", "User One", "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := repo.SaveProfile("22222222222222222", "User Two", "")
	if err != nil {
		t.Fatal(err)
	}
	sync := func(profileID int64, sets ...SetSyncUpdate) {
		t.Helper()
		if err := repo.SaveGameSync(GameSyncUpdate{
			ProfileID: profileID, AppID: 10, Name: "Game", HasAchievements: true, AchievementStatus: "ok",
			SyncedAt: "2026-01-01T00:00:00Z", Sets: sets,
		}); err != nil {
			t.Fatal(err)
		}
	}
	base := SetSyncUpdate{GroupID: 0, TotalAchievements: 1, UnlockedAchievements: 1, IsCompleted: true}
	extra := SetSyncUpdate{GroupID: 1, TotalAchievements: 2}
	requireHistory := func(name string, profileID, groupID int64, wantExists, wantHistory bool) {
		t.Helper()
		state, err := repo.ProfileGame(profileID, 10, groupID)
		if err != nil {
			t.Fatal(err)
		}
		if state.Exists != wantExists || state.HasHistory != wantHistory {
			t.Fatalf("%s: ProfileGame exists=%v history=%v, want exists=%v history=%v", name, state.Exists, state.HasHistory, wantExists, wantHistory)
		}
	}

	sync(profile.ID, base, extra)
	requireHistory("existing row", profile.ID, 1, true, false)

	sync(profile.ID, base)
	requireHistory("pruned set with snapshot", profile.ID, 1, false, true)
	requireHistory("set never seen", profile.ID, 2, false, false)
	requireHistory("kept base", profile.ID, 0, true, false)

	sync(other.ID, base)
	requireHistory("other profile never saw the set", other.ID, 1, false, false)
}
