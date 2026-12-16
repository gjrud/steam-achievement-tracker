package repository

import (
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"testing"
)

// ToggleNotInterested flips the flag and writes its tag in one transaction. When the tag write fails, the flag must
// not stay toggled.
func TestToggleNotInterestedIsAtomic(t *testing.T) {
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

	if err := repo.ToggleNotInterested(profile.ID, 10, 0); err == nil {
		t.Fatal("err = nil, want the blocked tag write to fail the toggle")
	}
	var flag int
	err = db.QueryRow(`select not_interested from profile_game_flags where profile_id=? and appid=? and groupid=?`, profile.ID, 10, 0).Scan(&flag)
	if !errors.Is(err, sql.ErrNoRows) && (err != nil || flag != 0) {
		t.Fatalf("flag = %d (err %v), want no toggled flag after the failed toggle", flag, err)
	}

	if _, err := db.Exec(`drop trigger block_tag_insert`); err != nil {
		t.Fatal(err)
	}
	if err := repo.ToggleNotInterested(profile.ID, 10, 0); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`select not_interested from profile_game_flags where profile_id=? and appid=? and groupid=?`, profile.ID, 10, 0).Scan(&flag); err != nil || flag != 1 {
		t.Fatalf("flag = %d (err %v), want 1 after a working toggle", flag, err)
	}
}

// The flag toggles on and off, and the tag follows it on an incomplete entry.
func TestToggleNotInterestedFlipsFlagAndTag(t *testing.T) {
	repo := testRepository(t)
	profile := saveTestProfile(t, repo, "11111111111111111", "User One")
	saveSeedGame(t, repo, profile.ID, 41, "Toggle Game", 60,
		dashboardSeed{GroupID: 0, Total: 10, Unlocked: 1, Percent: 10, Score: 10, Playtime: 60})
	assertTag(t, repo, profile.ID, 41, 0, "not_interested", false)

	if err := repo.ToggleNotInterested(profile.ID, 41, 0); err != nil {
		t.Fatal(err)
	}
	assertTag(t, repo, profile.ID, 41, 0, "not_interested", true)
	state, err := repo.ProfileGame(profile.ID, 41, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !state.NotInterested {
		t.Fatalf("state after toggle on = %#v, want NotInterested", state)
	}

	if err := repo.ToggleNotInterested(profile.ID, 41, 0); err != nil {
		t.Fatal(err)
	}
	assertTag(t, repo, profile.ID, 41, 0, "not_interested", false)
	assertCount(t, repo, `select count(*) from profile_game_flags where profile_id=? and appid=41 and groupid=0 and not_interested=0`, 1, profile.ID)
	state, err = repo.ProfileGame(profile.ID, 41, 0)
	if err != nil {
		t.Fatal(err)
	}
	if state.NotInterested {
		t.Fatalf("state after toggle off = %#v, want NotInterested cleared", state)
	}
}

// The tag exists only while the entry is incomplete. Completing it drops the tag, but the stored flag and the card's
// NotInterested field stay.
func TestNotInterestedTagOnlyWhileIncomplete(t *testing.T) {
	repo := testRepository(t)
	profile := saveTestProfile(t, repo, "11111111111111111", "User One")
	saveSeedGame(t, repo, profile.ID, 40, "Flagged Game", 60,
		dashboardSeed{GroupID: 0, Total: 10, Unlocked: 1, Percent: 10, Score: 10, NotInterested: true, Playtime: 60})
	assertTag(t, repo, profile.ID, 40, 0, "not_interested", true)

	saveSeedGame(t, repo, profile.ID, 40, "Flagged Game", 60,
		dashboardSeed{GroupID: 0, Total: 10, Unlocked: 10, Percent: 100, Score: 10, Completed: true, WasCompleted: true, Playtime: 60})
	assertTag(t, repo, profile.ID, 40, 0, "not_interested", false)
	assertCount(t, repo, `select count(*) from profile_game_flags where profile_id=? and appid=40 and groupid=0 and not_interested=1`, 1, profile.ID)

	dashboard, err := repo.Dashboard(profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	card := cardByEntryKey(t, dashboard.Completed, "40:0")
	if !card.NotInterested {
		t.Fatalf("completed card = %#v, want NotInterested kept from the stored flag", card)
	}
	if hasTagValue(card.Tags, "not_interested") {
		t.Fatalf("completed card tags = %v, want no not_interested tag", card.Tags)
	}
}

// A flag on a set with no profile_games entry (a Discovery-listed set) is stored, shows on its DiscoveryCard and
// ProfileGame, and creates no entry or tag.
func TestNotInterestedOnListedDiscoverySet(t *testing.T) {
	repo := testRepository(t)
	profile := saveTestProfile(t, repo, "11111111111111111", "User One")
	seedUnownedListing(t, repo, profile.ID, 600, "Listed Game", 30, unownedSet(1, 9601, "Listed Pack", 4, nil))

	if err := repo.ToggleNotInterested(profile.ID, 600, 1); err != nil {
		t.Fatal(err)
	}
	assertCount(t, repo, `select count(*) from profile_games where profile_id=? and appid=600`, 0, profile.ID)
	assertCount(t, repo, `select count(*) from profile_game_tags where profile_id=? and appid=600`, 0, profile.ID)
	assertCount(t, repo, `select count(*) from profile_game_flags where profile_id=? and appid=600 and groupid=1 and not_interested=1`, 1, profile.ID)

	dashboard, err := repo.Dashboard(profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	if card := discoveryByEntryKey(t, dashboard.Discovery, "600:1"); !card.NotInterested {
		t.Fatalf("discovery card = %#v, want NotInterested", card)
	}
	state, err := repo.ProfileGame(profile.ID, 600, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !state.NotInterested || state.Exists {
		t.Fatalf("ProfileGame of listed set = %#v, want NotInterested without an entry", state)
	}

	if err := repo.ToggleNotInterested(profile.ID, 600, 1); err != nil {
		t.Fatal(err)
	}
	dashboard, err = repo.Dashboard(profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	if card := discoveryByEntryKey(t, dashboard.Discovery, "600:1"); card.NotInterested {
		t.Fatalf("discovery card after toggle off = %#v, want NotInterested cleared", card)
	}
}

// A flag set on a Discovery-listed set survives the set becoming an owned stored entry. The entry is incomplete, so
// the tag exists and the card sits in the not-interested group of Not completed.
func TestNotInterestedSurvivesListedSetBecomingOwned(t *testing.T) {
	repo := testRepository(t)
	profile := saveTestProfile(t, repo, "11111111111111111", "User One")
	seedUnownedListing(t, repo, profile.ID, 600, "Listed Game", 30, unownedSet(1, 9601, "Listed Pack", 4, nil))
	if err := repo.ToggleNotInterested(profile.ID, 600, 1); err != nil {
		t.Fatal(err)
	}

	saveSeedGame(t, repo, profile.ID, 600, "Listed Game", 30,
		dashboardSeed{GroupID: 1, DLCAppID: 9601, SetName: "Listed Pack", Total: 4, Unlocked: 0, Percent: 0, Score: 10})
	assertCount(t, repo, `select count(*) from profile_games where profile_id=? and appid=600 and groupid=1`, 1, profile.ID)
	assertCount(t, repo, `select count(*) from profile_game_flags where profile_id=? and appid=600 and groupid=1 and not_interested=1`, 1, profile.ID)
	assertTag(t, repo, profile.ID, 600, 1, "not_interested", true)

	dashboard, err := repo.Dashboard(profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	card := cardByEntryKey(t, dashboard.Suggestions, "600:1")
	if !card.NotInterested || card.IsCompleted {
		t.Fatalf("suggestion card = %#v, want an incomplete NotInterested card", card)
	}
	if got := suggestionCategory(card); got != 2 {
		t.Fatalf("suggestion category = %d, want 2 (not-interested group)", got)
	}
}

// Discovery puts not-interested sets after all others. Inside each part the existing order holds: completed sets,
// then playtime.
func TestDiscoveryPutsNotInterestedLast(t *testing.T) {
	repo := testRepository(t)
	profile := saveTestProfile(t, repo, "11111111111111111", "User One")

	// Flagged sets 700 and 703 have the most playtime among the plain ones, so the flag alone decides their place.
	seedUnownedListing(t, repo, profile.ID, 700, "Flagged Big", 1000, unownedSet(1, 9700, "Pack", 2, nil))
	seedUnownedListing(t, repo, profile.ID, 701, "Plain Mid", 100, unownedSet(1, 9701, "Pack", 2, nil))
	seedUnownedListing(t, repo, profile.ID, 702, "Plain Low", 50, unownedSet(1, 9702, "Pack", 2, nil))
	seedUnownedListing(t, repo, profile.ID, 703, "Flagged Small", 10, unownedSet(1, 9703, "Pack", 2, nil))
	// 704 has a completed base entry, so it has one completed set; within the flagged part that outranks playtime.
	seedUnownedListing(t, repo, profile.ID, 704, "Flagged Done", 5, unownedSet(1, 9704, "Pack", 2, nil))
	saveSeedGame(t, repo, profile.ID, 704, "Flagged Done", 5,
		dashboardSeed{GroupID: 0, Total: 10, Unlocked: 10, Percent: 100, Completed: true, WasCompleted: true})
	for _, appID := range []int64{700, 703, 704} {
		if err := repo.ToggleNotInterested(profile.ID, appID, 1); err != nil {
			t.Fatal(err)
		}
	}

	dashboard, err := repo.Dashboard(profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"701:1", "702:1", "704:1", "700:1", "703:1"}
	if got := discoveryKeys(dashboard.Discovery); !reflect.DeepEqual(got, want) {
		t.Fatalf("discovery order = %v, want %v", got, want)
	}
}

// Not completed: candidates, then DLC-flagged, then not-interested, then no-achievements. A card with both flags is
// in the not-interested group. The no-achievements group sorts by name only.
func TestSuggestionGroupsOrderNotInterested(t *testing.T) {
	score := func(v float64) *float64 { return &v }
	cards := []GameCard{
		{AppID: 1, Name: "Zed Candidate", TotalAchievements: 10, UnlockedAchievements: 1, CompletionPercent: 10, SuggestionScore: score(50)},
		{AppID: 2, Name: "Aaa Not Interested", TotalAchievements: 10, SuggestionScore: score(90), NotInterested: true},
		{AppID: 3, Name: "Bbb Not Interested Low", TotalAchievements: 10, SuggestionScore: score(10), NotInterested: true},
		{AppID: 4, Name: "Ccc DLC Flagged", TotalAchievements: 10, SuggestionScore: score(80), MissingDLC: true},
		{AppID: 5, Name: "Ddd Both Flags", TotalAchievements: 10, SuggestionScore: score(99), MissingDLC: true, NotInterested: true},
		{AppID: 6, Name: "Eee No Achievements Both", TotalAchievements: 0, MissingDLC: true, NotInterested: true},
		{AppID: 7, Name: "Aaa No Achievements", TotalAchievements: 0},
	}

	list := filterSorted(cards, "suggestions")

	got := make([]int64, len(list))
	for i, c := range list {
		got[i] = c.AppID
	}
	want := []int64{1, 4, 5, 2, 3, 7, 6}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("suggestion order = %v, want %v (candidate < DLC-flagged < not-interested < no-achievements)", got, want)
	}
}
