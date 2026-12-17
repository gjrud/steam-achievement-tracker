package repository

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// seedUnownedListing syncs an app whose unowned DLC sets are listed only (profile_unowned_dlc_sets). It must run
// before saveSeedGame for the same app: the base sync prunes the app's entries it does not write, not the listed rows.
func seedUnownedListing(t *testing.T, repo *Repository, profileID, appID int64, name string, playtime int, sets ...UnownedSetUpdate) {
	t.Helper()
	now := time.Now().UTC().Format(time.RFC3339)
	if err := repo.SaveGameSync(GameSyncUpdate{
		ProfileID: profileID, AppID: appID, Name: name, PlaytimeForever: playtime,
		HasAchievements: true, AchievementStatus: "ok", SyncedAt: now,
		UnownedSets: sets, UnownedSetsKnown: true,
	}); err != nil {
		t.Fatal(err)
	}
}

func unownedSet(groupID, dlcAppID int64, name string, total int, avg *float64) UnownedSetUpdate {
	return UnownedSetUpdate{GroupID: groupID, DLCAppID: dlcAppID, Name: name, TotalAchievements: total, GlobalAvgPercent: avg}
}

func discoveryKeys(cards []DiscoveryCard) []string {
	keys := make([]string, 0, len(cards))
	for _, c := range cards {
		keys = append(keys, c.EntryKey)
	}
	return keys
}

// Both sources are listed: listed sets (no entry) and stored dlc_not_owned entries, each with its own fields.
func TestDiscoveryListsBothUnownedSources(t *testing.T) {
	repo := testRepository(t)
	profile := saveTestProfile(t, repo, "11111111111111111", "User One")

	seedUnownedListing(t, repo, profile.ID, 300, "Listed Game", 30, unownedSet(1, 9301, "Listed Pack", 4, ptrFloat(12.5)))
	saveSeedGame(t, repo, profile.ID, 310, "Stored Game", 0,
		dashboardSeed{GroupID: 0, Total: 10, Unlocked: 10, Percent: 100, Completed: true, WasCompleted: true},
		dashboardSeed{GroupID: 2, DLCAppID: 9311, SetName: "Stored Pack", Total: 6, Unlocked: 0, DLCNotOwned: true})

	dashboard, err := repo.Dashboard(profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Sort: the stored app has one completed entry (CompletedSets 1), the listed app none, so it comes second.
	if want := []string{"310:2", "300:1"}; !reflect.DeepEqual(discoveryKeys(dashboard.Discovery), want) {
		t.Fatalf("discovery keys = %v, want %v", discoveryKeys(dashboard.Discovery), want)
	}
	listed := discoveryByEntryKey(t, dashboard.Discovery, "300:1")
	if listed.DLCAppID != 9301 || listed.SetName != "Listed Pack" || listed.GameName != "Listed Game" || listed.Name != "Listed Game – Listed Pack" ||
		listed.TotalAchievements != 4 || listed.PlaytimeForever != 30 || listed.CompletedSets != 0 ||
		listed.GlobalAvgPercent == nil || *listed.GlobalAvgPercent != 12.5 {
		t.Fatalf("listed card = %#v, want unowned 9301 set of Listed Game with 4 achievements, 30 minutes, avg 12.5", listed)
	}
	stored := discoveryByEntryKey(t, dashboard.Discovery, "310:2")
	if stored.DLCAppID != 9311 || stored.TotalAchievements != 6 || stored.CompletedSets != 1 || stored.GlobalAvgPercent == nil || *stored.GlobalAvgPercent != 42 {
		t.Fatalf("stored card = %#v, want dlc_not_owned set 9311 with completed count 1 and stored avg 42", stored)
	}
	// Neither source reaches the Not completed view.
	if len(dashboard.Suggestions) != 0 {
		t.Fatalf("suggestions = %d cards, want none (the base is completed, the DLC sets are unowned)", len(dashboard.Suggestions))
	}
}

// Sort: completed sets (count), playtime, global average (nil last), then name and entry key.
func TestDiscoverySortOrderNullsLastAndTieBreaks(t *testing.T) {
	repo := testRepository(t)
	profile := saveTestProfile(t, repo, "11111111111111111", "User One")

	// 501: two completed entries (base and an owned set) and the most completed sets.
	seedUnownedListing(t, repo, profile.ID, 501, "Top Game", 10, unownedSet(1, 9501, "Pack", 3, ptrFloat(1)))
	saveSeedGame(t, repo, profile.ID, 501, "Top Game", 10,
		dashboardSeed{GroupID: 0, Total: 10, Unlocked: 10, Percent: 100, Completed: true, WasCompleted: true},
		dashboardSeed{GroupID: 2, Total: 3, Unlocked: 3, Percent: 100, Completed: true, WasCompleted: true})
	// One completed entry each. Same playtime for 502, 503, 504: avg nil last; 503 and 504 share avg 30 and sort by name.
	for _, app := range []struct {
		appID int64
		name  string
		avg   *float64
	}{{502, "Nil Avg Game", nil}, {503, "Bravo Game", ptrFloat(30)}, {504, "Alpha Game", ptrFloat(30)}} {
		seedUnownedListing(t, repo, profile.ID, app.appID, app.name, 500, unownedSet(1, app.appID+9000, "Pack", 2, app.avg))
		saveSeedGame(t, repo, profile.ID, app.appID, app.name, 500,
			dashboardSeed{GroupID: 0, Total: 10, Unlocked: 10, Percent: 100, Completed: true, WasCompleted: true})
	}
	// No completed entry: playtime next. 506 and 505 share playtime 900 and sort by name; 507 has no playtime.
	seedUnownedListing(t, repo, profile.ID, 505, "Zed Game", 900, unownedSet(1, 9505, "Pack", 2, nil))
	seedUnownedListing(t, repo, profile.ID, 506, "Able Game", 900, unownedSet(1, 9506, "Pack", 2, nil))
	seedUnownedListing(t, repo, profile.ID, 507, "Empty Playtime", 0, unownedSet(1, 9507, "Pack", 2, nil))

	dashboard, err := repo.Dashboard(profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"501:1", "504:1", "503:1", "502:1", "506:1", "505:1", "507:1"}
	if got := discoveryKeys(dashboard.Discovery); !reflect.DeepEqual(got, want) {
		t.Fatalf("discovery order = %v, want %v", got, want)
	}
	if c := discoveryByEntryKey(t, dashboard.Discovery, "501:1"); c.CompletedSets != 2 {
		t.Fatalf("completed count of 501 = %d, want 2 (base and owned set, raw count)", c.CompletedSets)
	}
	if c := discoveryByEntryKey(t, dashboard.Discovery, "502:1"); c.GlobalAvgPercent != nil {
		t.Fatalf("avg of 502 = %v, want nil", *c.GlobalAvgPercent)
	}
}

// Apps the profile does not own, and sets that are disabled or have no achievements, are left out.
func TestDiscoveryExcludesDisabledAndNotOwnedApps(t *testing.T) {
	repo := testRepository(t)
	profile := saveTestProfile(t, repo, "11111111111111111", "User One")

	seedUnownedListing(t, repo, profile.ID, 601, "Disabled Set", 5, unownedSet(1, 9601, "Pack", 2, nil))
	if err := repo.DisableProfileGame(profile.ID, 601, 1); err != nil {
		t.Fatal(err)
	}
	seedUnownedListing(t, repo, profile.ID, 602, "Removed From Library", 5, unownedSet(1, 9602, "Pack", 2, nil))
	seedUnownedListing(t, repo, profile.ID, 603, "No Achievements Set", 5, unownedSet(1, 9603, "Pack", 0, nil))
	seedUnownedListing(t, repo, profile.ID, 604, "Still Owned", 5, unownedSet(1, 9604, "Pack", 2, nil))
	if err := repo.SaveOwnedGames(profile.ID, []GameRecord{
		{AppID: 601, Name: "Disabled Set", PlaytimeForever: 5},
		{AppID: 603, Name: "No Achievements Set", PlaytimeForever: 5},
		{AppID: 604, Name: "Still Owned", PlaytimeForever: 5},
	}); err != nil {
		t.Fatal(err)
	}

	dashboard, err := repo.Dashboard(profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"604:1"}; !reflect.DeepEqual(discoveryKeys(dashboard.Discovery), want) {
		t.Fatalf("discovery keys = %v, want %v", discoveryKeys(dashboard.Discovery), want)
	}
	assertCount(t, repo, `select count(*) from profile_unowned_dlc_sets where profile_id=? and appid=602`, 0, profile.ID)
}

// A cached DLC cover is shown for the set; without one the game's cover is shown (as for every set).
func TestDiscoveryCoverUsesDLCThenGameCover(t *testing.T) {
	repo := testRepository(t)
	profile := saveTestProfile(t, repo, "11111111111111111", "User One")
	seedUnownedListing(t, repo, profile.ID, 700, "Cover Game", 5,
		unownedSet(1, 9700, "With DLC Cover", 2, nil),
		unownedSet(2, 9702, "Without DLC Cover", 2, nil))
	if err := repo.SaveCover(CoverUpdate{ImageAppID: 9700, Kind: "hero", FileName: "dlc.jpg", Cached: true, Downloaded: true}); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveCover(CoverUpdate{ImageAppID: 700, Kind: "library", FileName: "game.jpg", Cached: true, Downloaded: true}); err != nil {
		t.Fatal(err)
	}

	dashboard, err := repo.Dashboard(profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	dlcCover := discoveryByEntryKey(t, dashboard.Discovery, "700:1")
	if !strings.HasPrefix(dlcCover.CoverURL, "/game-covers/9700/dlc.jpg") || dlcCover.CoverKind != "hero" {
		t.Fatalf("DLC cover = %q (%s), want the DLC's own cover", dlcCover.CoverURL, dlcCover.CoverKind)
	}
	gameCover := discoveryByEntryKey(t, dashboard.Discovery, "700:2")
	if !strings.HasPrefix(gameCover.CoverURL, "/game-covers/700/game.jpg") || gameCover.CoverKind != "library" {
		t.Fatalf("fallback cover = %q (%s), want the game's cover", gameCover.CoverURL, gameCover.CoverKind)
	}
}

// Listed rows never create profile entries, snapshots or tags, and the counters are unchanged by them.
func TestUnownedListingAddsNoEntriesOrCounters(t *testing.T) {
	repo := testRepository(t)
	profile := saveTestProfile(t, repo, "11111111111111111", "User One")
	seedUnownedListing(t, repo, profile.ID, 800, "Quiet Game", 5, unownedSet(1, 9800, "Pack", 8, ptrFloat(3)))

	assertCount(t, repo, `select count(*) from profile_games where profile_id=? and appid=800`, 0, profile.ID)
	assertCount(t, repo, `select count(*) from game_snapshots where profile_id=? and appid=800`, 0, profile.ID)
	assertCount(t, repo, `select count(*) from profile_game_tags where profile_id=? and appid=800`, 0, profile.ID)
	summary, err := repo.Summary(profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	if summary.TotalAchievementsAvailable != 0 || summary.GamesWithAchievementsCount != 0 || summary.CompletedSetsCount != 0 {
		t.Fatalf("summary = %#v, want no achievements or completed sets counted for the listed set", summary)
	}
	dashboard, err := repo.Dashboard(profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(dashboard.Suggestions) != 0 || len(dashboard.Completed) != 0 || len(dashboard.Warnings) != 0 || len(dashboard.Disabled) != 0 {
		t.Fatalf("lists = %d/%d/%d/%d, want all empty", len(dashboard.Suggestions), len(dashboard.Completed), len(dashboard.Warnings), len(dashboard.Disabled))
	}
}

// The listed rows of an app are replaced when the ownership answer is known. Without it (UnownedSetsKnown false, as
// for an empty groups answer), the rows are kept, except the rows of the sets written as entries in that sync: a set
// the profile now has as an entry is not also listed.
func TestUnownedRowsReplaceOnlyWhenKnown(t *testing.T) {
	repo := testRepository(t)
	profile := saveTestProfile(t, repo, "11111111111111111", "User One")
	seedUnownedListing(t, repo, profile.ID, 900, "Replaced Game", 5,
		unownedSet(1, 9901, "Kept", 2, nil), unownedSet(2, 9902, "Owned Later", 2, nil))

	now := time.Now().UTC().Format(time.RFC3339)
	// Unknown ownership: set 2 is written as an entry, so its listing goes; set 1 is kept.
	if err := repo.SaveGameSync(GameSyncUpdate{
		ProfileID: profile.ID, AppID: 900, Name: "Replaced Game", PlaytimeForever: 5, HasAchievements: true, AchievementStatus: "ok", SyncedAt: now,
		Sets: []SetSyncUpdate{
			{GroupID: 0, TotalAchievements: 1, UnlockedAchievements: 1, CompletionPercent: 100, IsCompleted: true},
			{GroupID: 2, TotalAchievements: 1, UnlockedAchievements: 1, CompletionPercent: 100, IsCompleted: true},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if got := storedUnownedGroups(t, repo, profile.ID, 900); !reflect.DeepEqual(got, []int64{1}) {
		t.Fatalf("unknown ownership left groups %v, want [1]", got)
	}

	// Known ownership with only set 3 unowned: the app's rows are replaced by it.
	seedUnownedListing(t, repo, profile.ID, 900, "Replaced Game", 5, unownedSet(3, 9903, "New", 2, nil))
	if got := storedUnownedGroups(t, repo, profile.ID, 900); !reflect.DeepEqual(got, []int64{3}) {
		t.Fatalf("known ownership groups = %v, want [3]", got)
	}
}

func storedUnownedGroups(t *testing.T, repo *Repository, profileID, appID int64) []int64 {
	t.Helper()
	rows, err := repo.db.Query(`select groupid from profile_unowned_dlc_sets where profile_id=? and appid=? order by groupid`, profileID, appID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var groups []int64
	for rows.Next() {
		var g int64
		if err := rows.Scan(&g); err != nil {
			t.Fatal(err)
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return groups
}

// Clearing a profile removes its listed rows; a DLC cover that another profile still lists stays.
func TestClearProfileDataRemovesUnownedListingsAndCovers(t *testing.T) {
	repo := testRepository(t)
	first := saveTestProfile(t, repo, "11111111111111111", "User One")
	second := saveTestProfile(t, repo, "22222222222222222", "User Two")
	seedUnownedListing(t, repo, first.ID, 1000, "Only First", 5, unownedSet(1, 10001, "Pack", 2, nil))
	seedUnownedListing(t, repo, second.ID, 1100, "Shared", 5, unownedSet(1, 11001, "Pack", 2, nil))
	seedUnownedListing(t, repo, first.ID, 1100, "Shared", 5, unownedSet(1, 11001, "Pack", 2, nil))
	for _, id := range []int64{10001, 11001} {
		if err := repo.SaveCover(CoverUpdate{ImageAppID: id, Kind: "hero", FileName: "c.jpg", Cached: true, Downloaded: true}); err != nil {
			t.Fatal(err)
		}
	}

	removed := clearProfileDataWithin(t, repo, first.ID)
	if !reflect.DeepEqual(removed, []int64{10001}) {
		t.Fatalf("removed covers = %v, want [10001] (11001 is still listed by the second profile)", removed)
	}
	assertCount(t, repo, `select count(*) from profile_unowned_dlc_sets where profile_id=?`, 0, first.ID)
	assertCount(t, repo, `select count(*) from games where appid=1000`, 0)
	assertCount(t, repo, `select count(*) from games where appid=1100`, 1)
	assertCount(t, repo, `select count(*) from cover_images where image_appid=11001`, 1)
	if _, ok, err := repo.GetCover(10001); err != nil || ok {
		t.Fatalf("cover 10001 ok=%v err=%v, want removed", ok, err)
	}
}

// Removing an app's ownership flags out its listed rows at the same time (SaveOwnedGames sweep). Covered above for
// Dashboard; this one checks the rows directly.
func TestSaveOwnedGamesSweepsUnownedListingsOfUnownedApps(t *testing.T) {
	repo := testRepository(t)
	profile := saveTestProfile(t, repo, "11111111111111111", "User One")
	seedUnownedListing(t, repo, profile.ID, 1200, "Dropped", 5, unownedSet(1, 12001, "Pack", 2, nil))
	if err := repo.SaveOwnedGames(profile.ID, nil); err != nil {
		t.Fatal(err)
	}
	assertCount(t, repo, `select count(*) from profile_unowned_dlc_sets where profile_id=?`, 0, profile.ID)
}

// The Discovery read must not scan its base tables. The SQL is the shipped constant, bound the way loadDiscoveryCards
// binds it (profile id twice, then the disabled app id array).
func TestDiscoveryCardsQueryUsesIndexes(t *testing.T) {
	repo := testRepository(t)
	plan := queryPlan(t, repo.db, discoveryCardsSQL, int64(1), int64(1), "[]")
	assertNoFullScan(t, "discovery", plan, "u", "p", "pg", "gs", "f", "po", "g", "ci", "own", "c")
	assertPlanSearchCount(t, "discovery listed rows", plan, "u", "sqlite_autoindex_profile_unowned_dlc_sets_1", 1)
}

// requireDiscoveryEntryKeys fails unless the Discovery list has exactly the given entry keys, in order.
func requireDiscoveryEntryKeys(t *testing.T, repo *Repository, profileID int64, want ...string) {
	t.Helper()
	dashboard, err := repo.Dashboard(profileID)
	if err != nil {
		t.Fatal(err)
	}
	if got := discoveryKeys(dashboard.Discovery); !slices.Equal(got, want) {
		t.Fatalf("discovery keys = %v, want %v", got, want)
	}
}

// The sync skips an app whose entries are all disabled (DisabledProfileGameIDs), so its listed sets are hidden too.
// An app with one enabled entry is not skipped and its listed sets stay. Re-enabling restores them: the rows are kept.
func TestDiscoveryFollowsSyncDisabledRule(t *testing.T) {
	repo := testRepository(t)
	profile := saveTestProfile(t, repo, "11111111111111111", "User One")
	seedUnownedListing(t, repo, profile.ID, 610, "Partly Disabled", 5, unownedSet(1, 9610, "Pack", 2, nil))
	saveSeedGame(t, repo, profile.ID, 610, "Partly Disabled", 5,
		dashboardSeed{GroupID: 0, Total: 4, Unlocked: 4, Percent: 100, Completed: true, WasCompleted: true},
		dashboardSeed{GroupID: 2, Total: 2, Unlocked: 1, Percent: 50})

	if err := repo.DisableProfileGame(profile.ID, 610, 0); err != nil {
		t.Fatal(err)
	}
	requireDiscoveryEntryKeys(t, repo, profile.ID, "610:1") // set 2 is still enabled: the app is not skipped

	if err := repo.DisableProfileGame(profile.ID, 610, 2); err != nil {
		t.Fatal(err)
	}
	requireDiscoveryEntryKeys(t, repo, profile.ID) // every entry disabled: hidden
	assertCount(t, repo, `select count(*) from profile_unowned_dlc_sets where profile_id=? and appid=610`, 1, profile.ID)

	if err := repo.EnableProfileGame(profile.ID, 610, 0); err != nil {
		t.Fatal(err)
	}
	requireDiscoveryEntryKeys(t, repo, profile.ID, "610:1") // base enabled again: shown again
}

// A listed row whose set is also a stored entry is left out of the listed branch, so the set appears once.
func TestDiscoveryNeverListsSetTwice(t *testing.T) {
	repo := testRepository(t)
	profile := saveTestProfile(t, repo, "11111111111111111", "User One")
	saveSeedGame(t, repo, profile.ID, 630, "Twice Game", 5,
		dashboardSeed{GroupID: 0, Total: 2, Unlocked: 2, Percent: 100, Completed: true, WasCompleted: true},
		dashboardSeed{GroupID: 2, DLCAppID: 9632, SetName: "Pack", Total: 2, Unlocked: 0, DLCNotOwned: true})
	// Written directly: the sync never leaves a stored set listed, so this state is only reachable by a bad write.
	if _, err := repo.db.Exec(`insert into profile_unowned_dlc_sets(profile_id, appid, groupid, dlcappid, name, sort_order, total_achievements, global_avg_percent, updated_at)
		values(?,?,?,?,?,?,?,?,?)`, profile.ID, 630, 2, 9632, "Pack", 0, 2, nil, "2026-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	requireDiscoveryEntryKeys(t, repo, profile.ID, "630:2")
}

// A DLC set flagged newly incomplete gets no new-achievements tag and is not counted while the DLC is not owned. The
// stored flag stays, so the tag and the count return once the DLC is owned again.
func TestUnownedDLCSetNewFlagHiddenWhileNotOwned(t *testing.T) {
	repo := testRepository(t)
	profile := saveTestProfile(t, repo, "11111111111111111", "User One")
	base := dashboardSeed{GroupID: 0, Total: 2, Unlocked: 2, Percent: 100, Completed: true, WasCompleted: true}
	owned := dashboardSeed{GroupID: 1, DLCAppID: 9640, SetName: "Pack", Total: 4, Unlocked: 1, Percent: 25, NewlyIncomplete: true}
	newTag := func() int {
		var n int
		if err := repo.db.QueryRow(`select count(*) from profile_game_tags where profile_id=? and appid=640 and groupid=1 and tag='new_achievements_added'`, profile.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	newlyCount := func() int {
		summary, err := repo.Summary(profile.ID)
		if err != nil {
			t.Fatal(err)
		}
		return summary.NewlyIncompleteGamesCount
	}

	saveSeedGame(t, repo, profile.ID, 640, "Flagged DLC", 5, base, owned)
	if newTag() != 1 || newlyCount() != 1 {
		t.Fatalf("owned flagged set: tag=%d count=%d, want 1 and 1", newTag(), newlyCount())
	}

	unowned := owned
	unowned.DLCNotOwned = true
	saveSeedGame(t, repo, profile.ID, 640, "Flagged DLC", 5, base, unowned)
	if state, err := repo.ProfileGame(profile.ID, 640, 1); err != nil || !state.DLCNotOwned || !state.NewlyIncomplete {
		t.Fatalf("unowned flagged set = %#v (err %v), want dlc_not_owned and still newly incomplete", state, err)
	}
	if newTag() != 0 || newlyCount() != 0 {
		t.Fatalf("unowned flagged set: tag=%d count=%d, want 0 and 0", newTag(), newlyCount())
	}

	saveSeedGame(t, repo, profile.ID, 640, "Flagged DLC", 5, base, owned)
	if newTag() != 1 || newlyCount() != 1 {
		t.Fatalf("owned again: tag=%d count=%d, want 1 and 1", newTag(), newlyCount())
	}
}
