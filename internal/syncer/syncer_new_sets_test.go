package syncer

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/gjrud/steam-achievement-tracker/internal/repository"
	"github.com/gjrud/steam-achievement-tracker/internal/steam"
)

// userAnswerWithGroups renders a user answer whose groups are given as raw JSON objects, so each group can carry
// is_achievable exactly as Steam sends it (true, false, absent). The unlocked keys are rendered as in userJSON.
func userAnswerWithGroups(unlocked []int64, groups ...string) string {
	as := make([]string, 0, len(unlocked))
	for _, key := range unlocked {
		as = append(as, fmt.Sprintf(`{"internal_key":%d,"unlocked":true,"unlock_time":1700000000}`, key))
	}
	return fmt.Sprintf(`{"response":{"achievements":[%s],"groups":[%s]}}`, strings.Join(as, ","), strings.Join(groups, ","))
}

// Regression (real shape of app 1217060): an unowned DLC 2111850 group is present in the user answer with
// is_achievable:false and nothing unlocked. On a first scan it is not stored; it is listed for Discovery instead.
func TestFullSyncDLCNotAchievableFirstScanIsListedNotStored(t *testing.T) {
	paths := testPaths(t)
	repo := openTestRepository(t, paths)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 1217060, Name: "Achievable Flag", PlaytimeForever: 10}})
	fake.gameBody[1217060] = gameJSON(
		[]groupFixture{{id: 0}, {id: 1, name: "Unowned DLC", dlc: 2111850}},
		[]achFixture{
			{name: "BASE", key: 1, group: 0},
			{name: "DLC_1", key: 2, group: 1}, {name: "DLC_2", key: 3, group: 1}, {name: "DLC_3", key: 4, group: 1},
			{name: "DLC_4", key: 5, group: 1}, {name: "DLC_5", key: 6, group: 1}, {name: "DLC_6", key: 7, group: 1},
		},
	)
	fake.userBody[1217060] = userAnswerWithGroups([]int64{1},
		`{"groupid":0,"is_achievable":true,"completed_achievements":1}`,
		`{"groupid":1,"is_achievable":false,"completed_achievements":0}`,
	)
	runFullSyncOK(t, repo, fake, profile)

	if state := requireProfileGame(t, repo, profile.ID, 1217060, 1); state.Exists {
		t.Fatalf("unowned DLC set state = %#v, want no entry on first scan", state)
	}
	if cards := cardsForApp(allCards(t, repo, profile.ID), 1217060); len(cards) != 1 || cards[0].GroupID != 0 {
		t.Fatalf("cards = %#v, want base entry only", cards)
	}
	if n := faultInt(t, paths, `select count(*) from profile_unowned_dlc_sets where profile_id=? and appid=1217060 and groupid=1 and dlcappid=2111850 and total_achievements=6`, profile.ID); n != 1 {
		t.Fatalf("listed unowned DLC row count = %d, want 1", n)
	}
	if card, ok := discoveryCardByKey(t, repo, profile.ID, "1217060:1"); !ok || card.DLCAppID != 2111850 || card.TotalAchievements != 6 {
		t.Fatalf("discovery card = %#v (found %v), want the unowned DLC set 1217060:1 with 6 achievements", card, ok)
	}
	requireNoNewAchievementsFlag(t, repo, profile.ID, 1217060)
}

// Regression (real shape of app 1217060): a DLC set stored while owned stays stored when Steam flips its group to
// is_achievable:false with no unlocks. It is kept and flagged dlc_not_owned, and the flip itself adds no
// new-set or new_achievements_added tag. When Steam stops flagging it, the set is owned again: unflagged and out of Discovery.
func TestFullSyncDLCNotAchievableFlipKeepsStoredSet(t *testing.T) {
	paths := testPaths(t)
	repo := openTestRepository(t, paths)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 1217061, Name: "Achievable Flip", PlaytimeForever: 10}})
	fake.gameBody[1217061] = gameJSON(
		[]groupFixture{{id: 0}, {id: 1, name: "Unowned DLC", dlc: 2111850}},
		[]achFixture{
			{name: "BASE", key: 1, group: 0},
			{name: "DLC_1", key: 2, group: 1}, {name: "DLC_2", key: 3, group: 1}, {name: "DLC_3", key: 4, group: 1},
			{name: "DLC_4", key: 5, group: 1}, {name: "DLC_5", key: 6, group: 1}, {name: "DLC_6", key: 7, group: 1},
		},
	)
	fake.userBody[1217061] = userAnswerWithGroups([]int64{1},
		`{"groupid":0,"is_achievable":true,"completed_achievements":1}`,
		`{"groupid":1,"is_achievable":true,"completed_achievements":0}`,
	)
	runFullSyncOK(t, repo, fake, profile)
	if set := requireProfileGame(t, repo, profile.ID, 1217061, 1); !set.Exists || set.DLCNotOwned {
		t.Fatalf("owned DLC set = %#v, want stored and not dlc_not_owned", set)
	}

	fake.userBody[1217061] = userAnswerWithGroups([]int64{1},
		`{"groupid":0,"is_achievable":true,"completed_achievements":1}`,
		`{"groupid":1,"is_achievable":false,"completed_achievements":0}`,
	)
	for sync := 1; sync <= 2; sync++ {
		runFullSyncOK(t, repo, fake, profile)
		set := requireProfileGame(t, repo, profile.ID, 1217061, 1)
		if !set.Exists || !set.DLCNotOwned || set.NewlyIncomplete {
			t.Fatalf("sync %d: stored set after flip = %#v, want kept, dlc_not_owned, not newly incomplete", sync, set)
		}
		// A stored dlc_not_owned entry is left out of the game views (Discovery lists it), so its tags are read from the table.
		if n := faultInt(t, paths, `select count(*) from profile_game_tags where profile_id=? and appid=1217061 and groupid=1 and tag='dlc_not_owned'`, profile.ID); n != 1 {
			t.Fatalf("sync %d: dlc_not_owned tag rows = %d, want 1", sync, n)
		}
		if n := faultInt(t, paths, `select count(*) from profile_game_tags where profile_id=? and appid=1217061 and tag='new_achievements_added'`, profile.ID); n != 0 {
			t.Fatalf("sync %d: new_achievements_added tag rows = %d, want 0 (the flip adds no new set)", sync, n)
		}
		requireNoNewAchievementsFlag(t, repo, profile.ID, 1217061)
		if _, ok := discoveryCardByKey(t, repo, profile.ID, "1217061:1"); !ok {
			t.Fatalf("sync %d: stored unowned DLC set is not in Discovery", sync)
		}
	}

	// Steam stops flagging the group: the stored set is owned again, so it leaves Discovery and the flag is cleared.
	fake.userBody[1217061] = userAnswerWithGroups([]int64{1},
		`{"groupid":0,"is_achievable":true,"completed_achievements":1}`,
		`{"groupid":1,"is_achievable":true,"completed_achievements":0}`,
	)
	runFullSyncOK(t, repo, fake, profile)
	if set := requireProfileGame(t, repo, profile.ID, 1217061, 1); !set.Exists || set.DLCNotOwned {
		t.Fatalf("flip back: set = %#v, want stored and not dlc_not_owned", set)
	}
	if n := faultInt(t, paths, `select count(*) from profile_game_tags where profile_id=? and appid=1217061 and groupid=1 and tag='dlc_not_owned'`, profile.ID); n != 0 {
		t.Fatalf("flip back: dlc_not_owned tag rows = %d, want 0", n)
	}
	if _, ok := discoveryCardByKey(t, repo, profile.ID, "1217061:1"); ok {
		t.Fatalf("flip back: owned DLC set is still in Discovery")
	}
}

// setGameResponse sets the game and user answers of one app for the next sync. The user answer lists every
// given group as present, so no DLC set is taken as not owned (these fixtures have no DLC binding).
func setGameResponse(fake *fakeSteamServer, appID int64, groups []groupFixture, achievements []achFixture, unlocked []int64) {
	present := make([]int64, 0, len(groups))
	for _, g := range groups {
		present = append(present, g.id)
	}
	fake.gameBody[appID] = gameJSON(groups, achievements)
	fake.userBody[appID] = userJSON(unlocked, present)
}

// setCard returns the dashboard card of one entry of an app.
func setCard(t *testing.T, repo *repository.Repository, profileID, appID, groupID int64) repository.GameCard {
	t.Helper()
	return findCard(t, cardsForApp(allCards(t, repo, profileID), appID), groupID)
}

// requireNoNewAchievementsFlag fails when any entry of the app carries the flag or the tag.
func requireNoNewAchievementsFlag(t *testing.T, repo *repository.Repository, profileID, appID int64) {
	t.Helper()
	for _, card := range cardsForApp(allCards(t, repo, profileID), appID) {
		if card.NewlyIncomplete || hasTag(card.Tags, "new_achievements_added") {
			t.Fatalf("entry %s = %#v, want no new-achievements flag or tag", card.EntryKey, card)
		}
	}
}

// A set that appears in a game scanned before is stored and, while incomplete, flagged and tagged.
func TestFullSyncNewSetOnScannedGameIsFlaggedWhenIncomplete(t *testing.T) {
	repo := testRepository(t)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 900, Name: "Scanned Game", PlaytimeForever: 10}})
	setGameResponse(fake, 900, []groupFixture{{id: 0}}, []achFixture{{name: "BASE", key: 1, group: 0}}, []int64{1})
	runFullSyncOK(t, repo, fake, profile)
	if state := requireProfileGame(t, repo, profile.ID, 900, 1); state.Exists {
		t.Fatalf("set 1 state before it appears = %#v, want no entry", state)
	}

	setGameResponse(fake, 900,
		[]groupFixture{{id: 0}, {id: 1, name: "Emergency Meeting"}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "MEET_1", key: 2, group: 1}, {name: "MEET_2", key: 3, group: 1}},
		[]int64{1, 2})
	runFullSyncOK(t, repo, fake, profile)

	set := requireProfileGame(t, repo, profile.ID, 900, 1)
	if !set.Exists || set.IsCompleted || !set.NewlyIncomplete {
		t.Fatalf("new set state = %#v, want stored, incomplete and newly incomplete", set)
	}
	card := setCard(t, repo, profile.ID, 900, 1)
	if card.TotalAchievements != 2 || card.UnlockedAchievements != 1 || !hasTag(card.Tags, "new_achievements_added") {
		t.Fatalf("new set card = %#v, want 1/2 with new_achievements_added", card)
	}
	if base := requireProfileGame(t, repo, profile.ID, 900, 0); base.NewlyIncomplete || !base.IsCompleted {
		t.Fatalf("base state = %#v, want completed and not flagged", base)
	}
	if base := setCard(t, repo, profile.ID, 900, 0); hasTag(base.Tags, "new_achievements_added") {
		t.Fatalf("base tags = %v, want no new_achievements_added", base.Tags)
	}
}

// A new set that is already fully unlocked is stored without the flag and the tag.
func TestFullSyncNewSetFullyUnlockedIsNotFlagged(t *testing.T) {
	repo := testRepository(t)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 901, Name: "Done Later", PlaytimeForever: 10}})
	setGameResponse(fake, 901, []groupFixture{{id: 0}}, []achFixture{{name: "BASE", key: 1, group: 0}}, []int64{1})
	runFullSyncOK(t, repo, fake, profile)

	setGameResponse(fake, 901,
		[]groupFixture{{id: 0}, {id: 1, name: "Already Done"}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "DONE_1", key: 2, group: 1}, {name: "DONE_2", key: 3, group: 1}},
		[]int64{1, 2, 3})
	runFullSyncOK(t, repo, fake, profile)

	set := requireProfileGame(t, repo, profile.ID, 901, 1)
	if !set.Exists || !set.IsCompleted || set.NewlyIncomplete {
		t.Fatalf("completed new set state = %#v, want stored, completed and not flagged", set)
	}
	requireNoNewAchievementsFlag(t, repo, profile.ID, 901)
}

// A new set with no countable achievement (all archived, or none at all) creates no entry and no tag.
func TestFullSyncNewSetWithoutCountableAchievementsCreatesNoEntry(t *testing.T) {
	cases := map[string][]achFixture{
		"all archived":    {{name: "OLD_1", key: 2, group: 1, archived: true}, {name: "OLD_2", key: 3, group: 1, archived: true}},
		"no achievements": nil,
	}
	for name, setAchievements := range cases {
		t.Run(name, func(t *testing.T) {
			repo := testRepository(t)
			profile := testProfile(t, repo)
			fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 902, Name: "Empty Set Game", PlaytimeForever: 10}})
			setGameResponse(fake, 902, []groupFixture{{id: 0}}, []achFixture{{name: "BASE", key: 1, group: 0}}, []int64{1})
			runFullSyncOK(t, repo, fake, profile)

			achievements := append([]achFixture{{name: "BASE", key: 1, group: 0}}, setAchievements...)
			setGameResponse(fake, 902, []groupFixture{{id: 0}, {id: 1, name: "Ghost Set"}}, achievements, []int64{1})
			runFullSyncOK(t, repo, fake, profile)

			if cards := cardsForApp(allCards(t, repo, profile.ID), 902); len(cards) != 1 || cards[0].GroupID != 0 {
				t.Fatalf("cards = %#v, want only the base entry", cards)
			}
			if state := requireProfileGame(t, repo, profile.ID, 902, 1); state.Exists || state.NewlyIncomplete {
				t.Fatalf("set state = %#v, want no entry and no flag", state)
			}
			requireNoNewAchievementsFlag(t, repo, profile.ID, 902)
		})
	}
}

// The first scan of a game flags none of its sets, however many there are.
func TestFullSyncFirstScanFlagsNoSet(t *testing.T) {
	repo := testRepository(t)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 903, Name: "Fresh Game", PlaytimeForever: 10}})
	setGameResponse(fake, 903,
		[]groupFixture{{id: 0}, {id: 1, name: "Set A"}, {id: 2, name: "Set B"}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "A_1", key: 2, group: 1}, {name: "B_1", key: 3, group: 2}, {name: "B_2", key: 4, group: 2}},
		[]int64{1, 2})
	runFullSyncOK(t, repo, fake, profile)

	if cards := cardsForApp(allCards(t, repo, profile.ID), 903); len(cards) != 3 {
		t.Fatalf("cards = %#v, want base and two sets", cards)
	}
	requireNoNewAchievementsFlag(t, repo, profile.ID, 903)
}

// A game that only has a SaveGameWarning placeholder (never synced) is still a first scan: no set is flagged.
func TestFullSyncFirstSuccessAfterPlaceholderFlagsNoSet(t *testing.T) {
	repo := testRepository(t)
	profile := testProfile(t, repo)
	if err := repo.SaveGameWarning(profile.ID, repository.GameRecord{AppID: 904, Name: "Placeholder Game"}, "Steam 503"); err != nil {
		t.Fatal(err)
	}
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 904, Name: "Placeholder Game", PlaytimeForever: 10}})
	setGameResponse(fake, 904,
		[]groupFixture{{id: 0}, {id: 1, name: "Set A"}, {id: 2, name: "Set B"}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "A_1", key: 2, group: 1}, {name: "B_1", key: 3, group: 2}},
		[]int64{1})
	runFullSyncOK(t, repo, fake, profile)

	if cards := cardsForApp(allCards(t, repo, profile.ID), 904); len(cards) != 3 {
		t.Fatalf("cards = %#v, want base and two sets", cards)
	}
	requireNoNewAchievementsFlag(t, repo, profile.ID, 904)
}

// A set that was stored, pruned (no longer eligible) and comes back keeps its snapshots, so it is not new.
func TestFullSyncPrunedSetThatReturnsIsNotFlagged(t *testing.T) {
	repo := testRepository(t)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 905, Name: "Returning Set", PlaytimeForever: 10}})
	setGameResponse(fake, 905, []groupFixture{{id: 0}}, []achFixture{{name: "BASE", key: 1, group: 0}}, []int64{1})
	runFullSyncOK(t, repo, fake, profile)

	setGameResponse(fake, 905,
		[]groupFixture{{id: 0}, {id: 1, name: "Extra"}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "EXTRA_1", key: 2, group: 1}, {name: "EXTRA_2", key: 3, group: 1}},
		[]int64{1})
	runFullSyncOK(t, repo, fake, profile)
	if state := requireProfileGame(t, repo, profile.ID, 905, 1); !state.NewlyIncomplete {
		t.Fatalf("set state after appearing = %#v, want newly incomplete", state)
	}

	setGameResponse(fake, 905,
		[]groupFixture{{id: 0}, {id: 1, name: "Extra", archived: true}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "EXTRA_1", key: 2, group: 1}, {name: "EXTRA_2", key: 3, group: 1}},
		[]int64{1})
	runFullSyncOK(t, repo, fake, profile)
	if state := requireProfileGame(t, repo, profile.ID, 905, 1); state.Exists {
		t.Fatalf("set state after archive = %#v, want pruned", state)
	}

	setGameResponse(fake, 905,
		[]groupFixture{{id: 0}, {id: 1, name: "Extra"}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "EXTRA_1", key: 2, group: 1}, {name: "EXTRA_2", key: 3, group: 1}},
		[]int64{1})
	runFullSyncOK(t, repo, fake, profile)
	if state := requireProfileGame(t, repo, profile.ID, 905, 1); !state.Exists || state.NewlyIncomplete {
		t.Fatalf("set state after return = %#v, want entry without the new-achievements flag", state)
	}
	if card := setCard(t, repo, profile.ID, 905, 1); hasTag(card.Tags, "new_achievements_added") {
		t.Fatalf("returned set tags = %v, want no new_achievements_added", card.Tags)
	}
}

// The flag of a new set stays on while the set is incomplete and clears once the set is completed.
func TestFullSyncNewSetFlagPersistsUntilCompleted(t *testing.T) {
	repo := testRepository(t)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 906, Name: "Sticky Flag", PlaytimeForever: 10}})
	setGameResponse(fake, 906, []groupFixture{{id: 0}}, []achFixture{{name: "BASE", key: 1, group: 0}}, []int64{1})
	runFullSyncOK(t, repo, fake, profile)

	incomplete := func() {
		setGameResponse(fake, 906,
			[]groupFixture{{id: 0}, {id: 1, name: "Late Set"}},
			[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "LATE_1", key: 2, group: 1}, {name: "LATE_2", key: 3, group: 1}},
			[]int64{1, 2})
	}
	incomplete()
	runFullSyncOK(t, repo, fake, profile)
	if state := requireProfileGame(t, repo, profile.ID, 906, 1); !state.NewlyIncomplete {
		t.Fatalf("set state after first sync = %#v, want newly incomplete", state)
	}

	incomplete()
	runFullSyncOK(t, repo, fake, profile)
	if state := requireProfileGame(t, repo, profile.ID, 906, 1); !state.NewlyIncomplete || state.IsCompleted {
		t.Fatalf("set state on following sync = %#v, want flag kept while incomplete", state)
	}
	if card := setCard(t, repo, profile.ID, 906, 1); !hasTag(card.Tags, "new_achievements_added") {
		t.Fatalf("set tags on following sync = %v, want new_achievements_added", card.Tags)
	}

	setGameResponse(fake, 906,
		[]groupFixture{{id: 0}, {id: 1, name: "Late Set"}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "LATE_1", key: 2, group: 1}, {name: "LATE_2", key: 3, group: 1}},
		[]int64{1, 2, 3})
	runFullSyncOK(t, repo, fake, profile)
	if state := requireProfileGame(t, repo, profile.ID, 906, 1); !state.IsCompleted || state.NewlyIncomplete {
		t.Fatalf("set state after completion = %#v, want completed and flag cleared", state)
	}
	requireNoNewAchievementsFlag(t, repo, profile.ID, 906)
}

// newlyIncomplete: a new set that is not completed is flagged; a completed one is not; a set that is not new
// keeps the rule it had before.
func TestNewlyIncompleteNewSetRule(t *testing.T) {
	cases := []struct {
		name      string
		prev      repository.ProfileGameState
		completed bool
		newSet    bool
		want      bool
	}{
		{name: "new incomplete set", newSet: true, want: true},
		{name: "new completed set", newSet: true, completed: true, want: false},
		{name: "not new, no history", want: false},
		{name: "not new, stored and completed before, same size", prev: repository.ProfileGameState{Exists: true, TotalAchievements: 3, IsCompleted: true, WasCompleted: true}, want: false},
		{name: "not new, sticky flag", prev: repository.ProfileGameState{Exists: true, NewlyIncomplete: true}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := newlyIncomplete(tc.prev, tc.completed, 3, tc.newSet); got != tc.want {
				t.Fatalf("newlyIncomplete = %v, want %v", got, tc.want)
			}
		})
	}
}

// A new set of a scanned game is added while the base set is incomplete, but without the flag or the tag. It still gets
// its entry, achievements, snapshot and counted totals.
func TestFullSyncNewSetWithIncompleteBaseIsNotFlagged(t *testing.T) {
	paths := testPaths(t)
	repo := openTestRepository(t, paths)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 940, Name: "Locked Base", PlaytimeForever: 10}})
	setGameResponse(fake, 940, []groupFixture{{id: 0}}, []achFixture{{name: "BASE", key: 1, group: 0}}, []int64{})
	runFullSyncOK(t, repo, fake, profile)

	setGameResponse(fake, 940,
		[]groupFixture{{id: 0}, {id: 1, name: "Late Set"}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "LATE_1", key: 2, group: 1}, {name: "LATE_2", key: 3, group: 1}},
		[]int64{2})
	runFullSyncOK(t, repo, fake, profile)

	set := requireProfileGame(t, repo, profile.ID, 940, 1)
	if !set.Exists || set.IsCompleted || set.NewlyIncomplete {
		t.Fatalf("new set state = %#v, want stored, incomplete and not newly incomplete", set)
	}
	card := setCard(t, repo, profile.ID, 940, 1)
	if card.TotalAchievements != 2 || card.UnlockedAchievements != 1 || hasTag(card.Tags, "new_achievements_added") {
		t.Fatalf("new set card = %#v, want 1/2 without new_achievements_added", card)
	}
	if n := faultInt(t, paths, `select count(*) from profile_achievements where profile_id=? and appid=940 and apiname in ('LATE_1','LATE_2')`, profile.ID); n != 2 {
		t.Fatalf("achievement rows for the new set = %d, want 2", n)
	}
	if n := faultInt(t, paths, `select count(*) from game_snapshots where profile_id=? and appid=940 and groupid=1`, profile.ID); n != 1 {
		t.Fatalf("snapshot rows for the new set = %d, want 1", n)
	}
	if base := requireProfileGame(t, repo, profile.ID, 940, 0); base.NewlyIncomplete || base.IsCompleted {
		t.Fatalf("base state = %#v, want incomplete and not flagged", base)
	}
	requireSummaryCounts(t, repo, profile.ID, summaryCounts{owned: 1, achievements: 3, unlocked: 1})
}

// A game whose base set has no group-0 entry (here archived) is not flagged, even though the base set was complete at
// the last sync and its stored row still reads complete when the sync starts: no base entry in this sync keeps the gate closed.
func TestFullSyncNewSetWithoutBaseEntryIsNotFlagged(t *testing.T) {
	repo := testRepository(t)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 941, Name: "No Base Entry", PlaytimeForever: 10}})
	setGameResponse(fake, 941, []groupFixture{{id: 0}}, []achFixture{{name: "BASE", key: 1, group: 0}}, []int64{1})
	runFullSyncOK(t, repo, fake, profile)

	setGameResponse(fake, 941,
		[]groupFixture{{id: 0, archived: true}, {id: 1, name: "Late Set"}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "LATE_1", key: 2, group: 1}, {name: "LATE_2", key: 3, group: 1}},
		[]int64{2})
	runFullSyncOK(t, repo, fake, profile)

	if base := requireProfileGame(t, repo, profile.ID, 941, 0); base.Exists {
		t.Fatalf("base state = %#v, want no entry (archived)", base)
	}
	set := requireProfileGame(t, repo, profile.ID, 941, 1)
	if !set.Exists || set.NewlyIncomplete {
		t.Fatalf("new set state = %#v, want stored and not newly incomplete", set)
	}
	requireNoNewAchievementsFlag(t, repo, profile.ID, 941)
}

// Steam adds an achievement to the base set and a new set in one update. The base set was complete at the last sync,
// so it is flagged now, and the new set is flagged too: the gate accepts a base set that was complete at the last sync.
func TestFullSyncNewSetFlaggedWhenBaseLosesCompletionInSameUpdate(t *testing.T) {
	repo := testRepository(t)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 950, Name: "Base Grows", PlaytimeForever: 10}})
	setGameResponse(fake, 950, []groupFixture{{id: 0}}, []achFixture{{name: "BASE", key: 1, group: 0}}, []int64{1})
	runFullSyncOK(t, repo, fake, profile)
	if base := requireProfileGame(t, repo, profile.ID, 950, 0); !base.IsCompleted {
		t.Fatalf("base state after first sync = %#v, want completed", base)
	}

	setGameResponse(fake, 950,
		[]groupFixture{{id: 0}, {id: 1, name: "Season Pass"}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "BASE_2", key: 2, group: 0}, {name: "SEASON_1", key: 3, group: 1}, {name: "SEASON_2", key: 4, group: 1}},
		[]int64{1, 3})
	runFullSyncOK(t, repo, fake, profile)

	if base := requireProfileGame(t, repo, profile.ID, 950, 0); base.IsCompleted || !base.NewlyIncomplete {
		t.Fatalf("base state = %#v, want incomplete and newly incomplete", base)
	}
	if card := setCard(t, repo, profile.ID, 950, 0); !hasTag(card.Tags, "new_achievements_added") {
		t.Fatalf("base tags = %v, want new_achievements_added", card.Tags)
	}
	set := requireProfileGame(t, repo, profile.ID, 950, 1)
	if !set.Exists || set.IsCompleted || !set.NewlyIncomplete {
		t.Fatalf("new set state = %#v, want stored, incomplete and newly incomplete", set)
	}
	if card := setCard(t, repo, profile.ID, 950, 1); card.TotalAchievements != 2 || card.UnlockedAchievements != 1 || !hasTag(card.Tags, "new_achievements_added") {
		t.Fatalf("new set card = %#v, want 1/2 with new_achievements_added", card)
	}
}

// The base set is only manually marked previously completed; it was not complete at the last sync and is incomplete
// now. A new set added now is not flagged: the manual mark does not open the gate, only completion does.
func TestFullSyncNewSetWithManuallyCompletedBaseIsNotFlagged(t *testing.T) {
	repo := testRepository(t)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 952, Name: "Manual Base", PlaytimeForever: 10}})
	setGameResponse(fake, 952, []groupFixture{{id: 0}}, []achFixture{{name: "BASE", key: 1, group: 0}}, []int64{})
	runFullSyncOK(t, repo, fake, profile)
	if err := repo.MarkGamePreviouslyCompleted(profile.ID, 952, 0); err != nil {
		t.Fatal(err)
	}

	setGameResponse(fake, 952,
		[]groupFixture{{id: 0}, {id: 1, name: "Late Set"}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "LATE_1", key: 2, group: 1}, {name: "LATE_2", key: 3, group: 1}},
		[]int64{2})
	runFullSyncOK(t, repo, fake, profile)

	if base := requireProfileGame(t, repo, profile.ID, 952, 0); !base.ManualWasCompleted || base.IsCompleted {
		t.Fatalf("base state = %#v, want manually marked and incomplete", base)
	}
	set := requireProfileGame(t, repo, profile.ID, 952, 1)
	if !set.Exists || set.NewlyIncomplete {
		t.Fatalf("new set state = %#v, want stored and not newly incomplete", set)
	}
	if card := setCard(t, repo, profile.ID, 952, 1); hasTag(card.Tags, "new_achievements_added") {
		t.Fatalf("new set tags = %v, want no new_achievements_added", card.Tags)
	}
}

// The gate is judged when the set is added. An unowned DLC set is still skipped while the base set is incomplete; once
// the DLC is owned it is stored without the flag, because the base set is incomplete at that sync.
func TestFullSyncOwnedLaterDLCSetWithIncompleteBaseIsNotFlagged(t *testing.T) {
	paths := testPaths(t)
	repo := openTestRepository(t, paths)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 942, Name: "Locked Base DLC", PlaytimeForever: 10}})
	setGameResponse(fake, 942, []groupFixture{{id: 0}}, []achFixture{{name: "BASE", key: 1, group: 0}}, []int64{})
	runFullSyncOK(t, repo, fake, profile)

	fake.gameBody[942] = gameJSON(
		[]groupFixture{{id: 0}, {id: 1, name: "Season Pass", dlc: 9421}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "DLC_1", key: 2, group: 1}, {name: "DLC_2", key: 3, group: 1}},
	)
	fake.userBody[942] = userJSON([]int64{}, []int64{0})
	runFullSyncOK(t, repo, fake, profile)
	if state := requireProfileGame(t, repo, profile.ID, 942, 1); state.Exists {
		t.Fatalf("unowned DLC set state = %#v, want no entry", state)
	}
	if n := faultInt(t, paths, `select count(*) from profile_unowned_dlc_sets where profile_id=? and appid=942 and groupid=1`, profile.ID); n != 1 {
		t.Fatalf("listed unowned DLC rows = %d, want 1", n)
	}

	fake.userBody[942] = userJSON([]int64{}, []int64{0, 1})
	runFullSyncOK(t, repo, fake, profile)
	set := requireProfileGame(t, repo, profile.ID, 942, 1)
	if !set.Exists || set.NewlyIncomplete || set.IsCompleted {
		t.Fatalf("DLC set after purchase = %#v, want stored, incomplete and not newly incomplete", set)
	}
	if card := setCard(t, repo, profile.ID, 942, 1); hasTag(card.Tags, "new_achievements_added") {
		t.Fatalf("DLC set tags after purchase = %v, want no new_achievements_added", card.Tags)
	}
	if n := faultInt(t, paths, `select count(*) from profile_unowned_dlc_sets where profile_id=? and appid=942`, profile.ID); n != 0 {
		t.Fatalf("unowned rows after purchase = %d, want 0", n)
	}
}

// baseEntry looks only at the group-0 entry: a complete DLC set does not stand in for the base set, and a base set
// with no countable achievement or no entry is not complete (the gate in saveEntries uses baseEntry and completed).
func TestBaseEntry(t *testing.T) {
	complete := achievementStats{total: 2, unlocked: 2}
	incomplete := achievementStats{total: 2, unlocked: 1}
	cases := []struct {
		name         string
		entries      []setEntry
		wantPresent  bool
		wantComplete bool
	}{
		{name: "no entries"},
		{name: "base complete", entries: []setEntry{{GroupID: 0, stats: complete}}, wantPresent: true, wantComplete: true},
		{name: "base incomplete", entries: []setEntry{{GroupID: 0, stats: incomplete}}, wantPresent: true},
		{name: "base without countable achievements", entries: []setEntry{{GroupID: 0, stats: achievementStats{}}}, wantPresent: true},
		{name: "only a DLC set, complete", entries: []setEntry{{GroupID: 1, stats: complete}}},
		{name: "DLC complete, base incomplete", entries: []setEntry{{GroupID: 1, stats: complete}, {GroupID: 0, stats: incomplete}}, wantPresent: true},
		{name: "base complete after a DLC set", entries: []setEntry{{GroupID: 1, stats: incomplete}, {GroupID: 0, stats: complete}}, wantPresent: true, wantComplete: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base, present := baseEntry(tc.entries)
			if present != tc.wantPresent {
				t.Fatalf("baseEntry present = %v, want %v", present, tc.wantPresent)
			}
			if done := present && base.stats.completed(); done != tc.wantComplete {
				t.Fatalf("base complete = %v, want %v", done, tc.wantComplete)
			}
		})
	}
}

// Base set incomplete at the last sync and still incomplete now, though it was completed earlier: a new set added now is
// not flagged. The gate reads the stored base row (is_completed at the last sync), not was_completed, and no manual mark
// is set. The base keeps its new-achievements flag from the sync that added its locked achievement.
func TestFullSyncNewSetNotFlaggedWhenBaseIncompleteAtLastSync(t *testing.T) {
	repo := testRepository(t)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 953, Name: "Lost Completion", PlaytimeForever: 10}})
	setGameResponse(fake, 953, []groupFixture{{id: 0}}, []achFixture{{name: "BASE", key: 1, group: 0}}, []int64{1})
	runFullSyncOK(t, repo, fake, profile)
	if base := requireProfileGame(t, repo, profile.ID, 953, 0); !base.IsCompleted || !base.WasCompleted {
		t.Fatalf("base state after first sync = %#v, want completed and was_completed", base)
	}

	setGameResponse(fake, 953,
		[]groupFixture{{id: 0}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "BASE_2", key: 2, group: 0}},
		[]int64{1})
	runFullSyncOK(t, repo, fake, profile)
	base := requireProfileGame(t, repo, profile.ID, 953, 0)
	if base.IsCompleted || !base.WasCompleted || base.ManualWasCompleted || !base.NewlyIncomplete {
		t.Fatalf("base state after locked achievement = %#v, want incomplete, was_completed, no manual mark, newly incomplete", base)
	}

	setGameResponse(fake, 953,
		[]groupFixture{{id: 0}, {id: 1, name: "Late Set"}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "BASE_2", key: 2, group: 0}, {name: "LATE_1", key: 3, group: 1}, {name: "LATE_2", key: 4, group: 1}},
		[]int64{1})
	runFullSyncOK(t, repo, fake, profile)

	set := requireProfileGame(t, repo, profile.ID, 953, 1)
	if !set.Exists || set.IsCompleted || set.NewlyIncomplete {
		t.Fatalf("new set state = %#v, want stored, incomplete and not newly incomplete", set)
	}
	if card := setCard(t, repo, profile.ID, 953, 1); card.TotalAchievements != 2 || hasTag(card.Tags, "new_achievements_added") {
		t.Fatalf("new set card = %#v, want 2 achievements without new_achievements_added", card)
	}
	if base := requireProfileGame(t, repo, profile.ID, 953, 0); base.IsCompleted || !base.NewlyIncomplete {
		t.Fatalf("base state after new set = %#v, want still incomplete and newly incomplete", base)
	}
	if card := setCard(t, repo, profile.ID, 953, 0); !hasTag(card.Tags, "new_achievements_added") {
		t.Fatalf("base tags = %v, want new_achievements_added kept", card.Tags)
	}
}

// Base set incomplete at the last sync and fully unlocked now, in the same sync that adds a new owned incomplete set: the
// gate accepts the base set complete now, so the new set is flagged.
func TestFullSyncNewSetFlaggedWhenBaseCompletesNow(t *testing.T) {
	repo := testRepository(t)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 954, Name: "Base Completes", PlaytimeForever: 10}})
	setGameResponse(fake, 954, []groupFixture{{id: 0}}, []achFixture{{name: "BASE", key: 1, group: 0}, {name: "BASE_2", key: 2, group: 0}}, []int64{1})
	runFullSyncOK(t, repo, fake, profile)
	if base := requireProfileGame(t, repo, profile.ID, 954, 0); base.IsCompleted {
		t.Fatalf("base state after first sync = %#v, want incomplete", base)
	}

	setGameResponse(fake, 954,
		[]groupFixture{{id: 0}, {id: 1, name: "Late Set"}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "BASE_2", key: 2, group: 0}, {name: "LATE_1", key: 3, group: 1}, {name: "LATE_2", key: 4, group: 1}},
		[]int64{1, 2, 3})
	runFullSyncOK(t, repo, fake, profile)

	if base := requireProfileGame(t, repo, profile.ID, 954, 0); !base.IsCompleted || base.NewlyIncomplete {
		t.Fatalf("base state = %#v, want completed and not newly incomplete", base)
	}
	set := requireProfileGame(t, repo, profile.ID, 954, 1)
	if !set.Exists || set.IsCompleted || !set.NewlyIncomplete {
		t.Fatalf("new set state = %#v, want stored, incomplete and newly incomplete", set)
	}
	if card := setCard(t, repo, profile.ID, 954, 1); card.TotalAchievements != 2 || card.UnlockedAchievements != 1 || !hasTag(card.Tags, "new_achievements_added") {
		t.Fatalf("new set card = %#v, want 1/2 with new_achievements_added", card)
	}
}

// A new DLC set the profile does not own is not added: no profile_games row, game_sets row, achievements, tag or
// cover request for its DLC id. Once the DLC is owned, the next sync adds it as a new set (flagged while incomplete
// and the base set is complete).
func TestFullSyncNewDLCSetNotOwnedIsSkipped(t *testing.T) {
	paths := testPaths(t)
	repo := openTestRepository(t, paths)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 907, Name: "Unowned DLC", PlaytimeForever: 10}})
	setGameResponse(fake, 907, []groupFixture{{id: 0}}, []achFixture{{name: "BASE", key: 1, group: 0}}, []int64{1})
	fake.store[9071] = storeFixture{hero: "hashed/hero_capsule.jpg"}
	fake.images["9071/hashed/hero_capsule.jpg"] = true
	svc := serviceWithImages(t, repo, fake, paths)
	runServiceOK(t, svc, profile)

	fake.gameBody[907] = gameJSON(
		[]groupFixture{{id: 0}, {id: 1, name: "Season Pass", dlc: 9071}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "DLC_1", key: 2, group: 1}, {name: "DLC_2", key: 3, group: 1}},
	)
	fake.userBody[907] = userJSON([]int64{1}, []int64{0})
	runServiceOK(t, svc, profile)

	if state := requireProfileGame(t, repo, profile.ID, 907, 1); state.Exists {
		t.Fatalf("unowned new DLC set state = %#v, want no entry", state)
	}
	if cards := cardsForApp(allCards(t, repo, profile.ID), 907); len(cards) != 1 || cards[0].GroupID != 0 {
		t.Fatalf("cards = %#v, want base entry only", cards)
	}
	if n := faultInt(t, paths, `select count(*) from game_sets where appid=? and groupid=1`, 907); n != 0 {
		t.Fatalf("game_sets rows for unowned DLC set = %d, want 0", n)
	}
	if n := faultInt(t, paths, `select count(*) from achievements where appid=? and groupid=1`, 907); n != 0 {
		t.Fatalf("achievements rows for unowned DLC set = %d, want 0", n)
	}
	if n := faultInt(t, paths, `select count(*) from profile_achievements where profile_id=? and appid=? and apiname in ('DLC_1','DLC_2')`, profile.ID, 907); n != 0 {
		t.Fatalf("profile achievement rows for unowned DLC set = %d, want 0", n)
	}
	if n := faultInt(t, paths, `select count(*) from game_snapshots where profile_id=? and appid=? and groupid=1`, profile.ID, 907); n != 0 {
		t.Fatalf("snapshot rows for unowned DLC set = %d, want 0", n)
	}
	if n := faultInt(t, paths, `select count(*) from profile_game_tags where profile_id=? and appid=? and groupid=1`, profile.ID, 907); n != 0 {
		t.Fatalf("tag rows for unowned DLC set = %d, want 0", n)
	}
	// The unowned set is listed for Discovery, so its DLC cover is fetched once (the set itself is not stored).
	if _, ok, err := repo.GetCover(9071); err != nil || !ok {
		t.Fatalf("cover row for unowned DLC: ok=%v err=%v, want a row", ok, err)
	}
	if got := fake.count("store", 9071); got != 1 {
		t.Fatalf("store lookups for unowned DLC = %d, want 1", got)
	}

	fake.userBody[907] = userJSON([]int64{1}, []int64{0, 1})
	runServiceOK(t, svc, profile)

	set := requireProfileGame(t, repo, profile.ID, 907, 1)
	if !set.Exists || !set.NewlyIncomplete {
		t.Fatalf("DLC set after purchase = %#v, want stored and newly incomplete", set)
	}
	card := setCard(t, repo, profile.ID, 907, 1)
	if card.DLCNotOwned || hasTag(card.Tags, "dlc_not_owned") || !hasTag(card.Tags, "new_achievements_added") {
		t.Fatalf("DLC set tags after purchase = %v (DLCNotOwned=%v), want new_achievements_added without dlc_not_owned", card.Tags, card.DLCNotOwned)
	}
	if got := fake.count("store", 9071); got != 1 {
		t.Fatalf("store lookups for DLC after purchase = %d, want 1", got)
	}
}

// The first scan of a game with an owned and an unowned DLC set stores only the owned one, and requests the cover
// of the owned DLC id only.
func TestFullSyncFirstScanStoresOnlyOwnedSets(t *testing.T) {
	paths := testPaths(t)
	repo := openTestRepository(t, paths)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 911, Name: "Season Game", PlaytimeForever: 10}})
	fake.gameBody[911] = gameJSON(
		[]groupFixture{{id: 0}, {id: 1, name: "Owned DLC", dlc: 9111}, {id: 2, name: "Unowned DLC", dlc: 9112}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "OWN_1", key: 2, group: 1}, {name: "LOCK_1", key: 3, group: 2}, {name: "LOCK_2", key: 4, group: 2}},
	)
	fake.userBody[911] = userJSON([]int64{1}, []int64{0, 1})
	fake.store[9111] = storeFixture{hero: "hashed/hero_capsule.jpg"}
	fake.images["9111/hashed/hero_capsule.jpg"] = true
	fake.store[9112] = storeFixture{hero: "hashed/hero_capsule.jpg"}
	fake.images["9112/hashed/hero_capsule.jpg"] = true

	requireSyncResult(t, runServiceOK(t, serviceWithImages(t, repo, fake, paths), profile), expectedSyncResult{status: "success", total: 1, synced: 1, failed: 0})
	cards := cardsForApp(allCards(t, repo, profile.ID), 911)
	if len(cards) != 2 {
		t.Fatalf("cards = %#v, want base and owned DLC set only", cards)
	}
	findCard(t, cards, 0)
	findCard(t, cards, 1)
	if state := requireProfileGame(t, repo, profile.ID, 911, 2); state.Exists {
		t.Fatalf("unowned DLC set state = %#v, want no entry", state)
	}
	if n := faultInt(t, paths, `select count(*) from game_sets where appid=? and groupid=2`, 911); n != 0 {
		t.Fatalf("game_sets rows for unowned DLC set = %d, want 0", n)
	}
	// The unowned set is listed for Discovery, so its cover is requested too.
	if got := fake.count("store", 9112); got != 1 {
		t.Fatalf("store lookups for unowned DLC = %d, want 1", got)
	}
	if got := fake.count("store", 9111); got != 1 {
		t.Fatalf("store lookups for owned DLC = %d, want 1", got)
	}
}

// A DLC set stored while owned stays when the DLC is no longer owned: it is kept, flagged and tagged on every sync.
func TestFullSyncStoredUnownedDLCSetIsKept(t *testing.T) {
	repo := testRepository(t)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 912, Name: "Lost DLC", PlaytimeForever: 10}})
	fake.gameBody[912] = gameJSON(
		[]groupFixture{{id: 0}, {id: 1, name: "Season Pass", dlc: 9121}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "DLC_1", key: 2, group: 1}},
	)
	fake.userBody[912] = userJSON([]int64{1, 2}, []int64{0, 1})
	runFullSyncOK(t, repo, fake, profile)
	if set := requireProfileGame(t, repo, profile.ID, 912, 1); !set.Exists {
		t.Fatalf("owned DLC set = %#v, want stored", set)
	}

	fake.userBody[912] = userJSON([]int64{1}, []int64{0})
	for sync := 1; sync <= 2; sync++ {
		runFullSyncOK(t, repo, fake, profile)
		set := requireProfileGame(t, repo, profile.ID, 912, 1)
		if !set.Exists || set.TotalAchievements != 1 {
			t.Fatalf("sync %d: stored unowned DLC set = %#v, want kept with 1 achievement", sync, set)
		}
		// A stored unowned set is not in the Not completed view; Discovery lists it.
		if cards := cardsForApp(allCards(t, repo, profile.ID), 912); len(cards) != 1 || cards[0].GroupID != 0 {
			t.Fatalf("sync %d: cards = %#v, want base entry only in Not completed", sync, cards)
		}
		if card, ok := discoveryCardByKey(t, repo, profile.ID, "912:1"); !ok || card.DLCAppID != 9121 || card.TotalAchievements != 1 {
			t.Fatalf("sync %d: discovery card = %#v (found %v), want the unowned DLC set 912:1", sync, card, ok)
		}
		// Owned game 912 (1 owned), base 1/1 unlocked; the unowned DLC set's 1 achievement stays out of the totals.
		requireSummaryCounts(t, repo, profile.ID, summaryCounts{owned: 1, achievements: 1, unlocked: 1})
	}
}

// Regression: an unowned DLC set of a game scanned before is listed (not stored), not tagged, and once the DLC is
// owned it is stored and flagged newly_incomplete, as a new set of a scanned game whose base set is complete, and its
// listing is removed.
func TestFullSyncUnownedDLCSetOwnedLaterIsNewlyIncomplete(t *testing.T) {
	paths := testPaths(t)
	repo := openTestRepository(t, paths)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 915, Name: "Later Owned", PlaytimeForever: 10}})
	setGameResponse(fake, 915, []groupFixture{{id: 0}}, []achFixture{{name: "BASE", key: 1, group: 0}}, []int64{1})
	svc := serviceWithImages(t, repo, fake, paths)
	runServiceOK(t, svc, profile)

	fake.gameBody[915] = gameJSON(
		[]groupFixture{{id: 0}, {id: 1, name: "Season Pass", dlc: 9151}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "DLC_1", key: 2, group: 1}, {name: "DLC_2", key: 3, group: 1}},
	)
	fake.userBody[915] = userJSON([]int64{1}, []int64{0})
	runServiceOK(t, svc, profile)
	if state := requireProfileGame(t, repo, profile.ID, 915, 1); state.Exists {
		t.Fatalf("unowned DLC set state = %#v, want no entry", state)
	}
	requireNoNewAchievementsFlag(t, repo, profile.ID, 915)
	if _, ok := discoveryCardByKey(t, repo, profile.ID, "915:1"); !ok {
		t.Fatal("unowned DLC set is not listed in Discovery")
	}

	fake.userBody[915] = userJSON([]int64{1}, []int64{0, 1})
	runServiceOK(t, svc, profile)
	set := requireProfileGame(t, repo, profile.ID, 915, 1)
	if !set.Exists || !set.NewlyIncomplete || set.IsCompleted {
		t.Fatalf("DLC set after purchase = %#v, want stored, incomplete and newly incomplete", set)
	}
	if card := setCard(t, repo, profile.ID, 915, 1); card.DLCNotOwned || !hasTag(card.Tags, "new_achievements_added") {
		t.Fatalf("DLC set card after purchase = %#v, want owned with new_achievements_added", card)
	}
	if _, ok := discoveryCardByKey(t, repo, profile.ID, "915:1"); ok {
		t.Fatal("owned DLC set still listed in Discovery")
	}
	if n := faultInt(t, paths, `select count(*) from profile_unowned_dlc_sets where profile_id=? and appid=?`, profile.ID, 915); n != 0 {
		t.Fatalf("unowned rows after purchase = %d, want 0", n)
	}
}

// A DLC set that was stored, pruned (archived, so it has snapshots) and returns while unowned is skipped, not added.
// Once owned again it is stored without the new-achievements flag, since it is not new (it has history).
func TestFullSyncPrunedUnownedDLCSetIsSkipped(t *testing.T) {
	repo := testRepository(t)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 913, Name: "Pruned DLC", PlaytimeForever: 10}})
	fake.gameBody[913] = gameJSON(
		[]groupFixture{{id: 0}, {id: 1, name: "Season Pass", dlc: 9131}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "DLC_1", key: 2, group: 1}, {name: "DLC_2", key: 3, group: 1}},
	)
	fake.userBody[913] = userJSON([]int64{1, 2}, []int64{0, 1})
	runFullSyncOK(t, repo, fake, profile)

	fake.gameBody[913] = gameJSON(
		[]groupFixture{{id: 0}, {id: 1, name: "Season Pass", dlc: 9131, archived: true}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "DLC_1", key: 2, group: 1}, {name: "DLC_2", key: 3, group: 1}},
	)
	fake.userBody[913] = userJSON([]int64{1}, []int64{0})
	runFullSyncOK(t, repo, fake, profile)
	if state := requireProfileGame(t, repo, profile.ID, 913, 1); state.Exists || !state.HasHistory {
		t.Fatalf("pruned DLC set state = %#v, want no entry with history", state)
	}

	fake.gameBody[913] = gameJSON(
		[]groupFixture{{id: 0}, {id: 1, name: "Season Pass", dlc: 9131}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "DLC_1", key: 2, group: 1}, {name: "DLC_2", key: 3, group: 1}},
	)
	runFullSyncOK(t, repo, fake, profile)
	if state := requireProfileGame(t, repo, profile.ID, 913, 1); state.Exists {
		t.Fatalf("returned unowned DLC set state = %#v, want skipped", state)
	}
	if cards := cardsForApp(allCards(t, repo, profile.ID), 913); len(cards) != 1 || cards[0].GroupID != 0 {
		t.Fatalf("cards = %#v, want base entry only", cards)
	}

	fake.userBody[913] = userJSON([]int64{1}, []int64{0, 1})
	runFullSyncOK(t, repo, fake, profile)
	state := requireProfileGame(t, repo, profile.ID, 913, 1)
	if !state.Exists || state.NewlyIncomplete {
		t.Fatalf("owned DLC set state = %#v, want stored without the new-achievements flag", state)
	}
	requireNoNewAchievementsFlag(t, repo, profile.ID, 913)
}

// Two profiles share a game. Profile B owns the DLC and stores its set. Profile A does not own it: its sync skips the
// set and its pruning must not touch B's rows (game_sets, achievements, snapshots, entry). The fake answers
// GetUserAchievements per app, not per SteamID, so the ownership answer is switched between the two syncs.
func TestFullSyncUnownedDLCSkipKeepsOtherProfileRows(t *testing.T) {
	paths := testPaths(t)
	repo := openTestRepository(t, paths)
	profileA := testProfile(t, repo)
	profileB, err := repo.SaveProfile("22222222222222222", "User Two", "")
	if err != nil {
		t.Fatal(err)
	}
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 914, Name: "Shared DLC", PlaytimeForever: 10}})
	fake.gameBody[914] = gameJSON(
		[]groupFixture{{id: 0}, {id: 1, name: "Season Pass", dlc: 9141}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "DLC_1", key: 2, group: 1}, {name: "DLC_2", key: 3, group: 1}},
	)
	fake.userBody[914] = userJSON([]int64{1, 2}, []int64{0, 1})
	runFullSyncOK(t, repo, fake, profileB)

	fake.userBody[914] = userJSON([]int64{1}, []int64{0})
	runFullSyncOK(t, repo, fake, profileA)

	if state := requireProfileGame(t, repo, profileA.ID, 914, 1); state.Exists {
		t.Fatalf("profile A DLC set = %#v, want no entry", state)
	}
	if n := faultInt(t, paths, `select count(*) from profile_games where profile_id=? and appid=? and groupid=1`, profileA.ID, 914); n != 0 {
		t.Fatalf("profile A profile_games rows for the DLC set = %d, want 0", n)
	}
	if base := requireProfileGame(t, repo, profileA.ID, 914, 0); !base.Exists {
		t.Fatalf("profile A base = %#v, want stored", base)
	}

	set := requireProfileGame(t, repo, profileB.ID, 914, 1)
	if !set.Exists || set.TotalAchievements != 2 || set.UnlockedAchievements != 1 {
		t.Fatalf("profile B DLC set = %#v, want stored with 1/2", set)
	}
	if card := setCard(t, repo, profileB.ID, 914, 1); card.DLCNotOwned || hasTag(card.Tags, "dlc_not_owned") {
		t.Fatalf("profile B DLC card = %#v, want owned without dlc_not_owned", card)
	}
	if n := faultInt(t, paths, `select count(*) from game_sets where appid=? and groupid=1`, 914); n != 1 {
		t.Fatalf("game_sets rows for the DLC set = %d, want 1 (B still holds it)", n)
	}
	if n := faultInt(t, paths, `select count(*) from profile_achievements where profile_id=? and appid=? and apiname in ('DLC_1','DLC_2')`, profileB.ID, 914); n != 2 {
		t.Fatalf("profile B achievement rows for the DLC set = %d, want 2", n)
	}
	if n := faultInt(t, paths, `select count(*) from game_snapshots where profile_id=? and appid=? and groupid=1`, profileB.ID, 914); n != 1 {
		t.Fatalf("profile B snapshots for the DLC set = %d, want 1", n)
	}
}

// The first scan of a game by a second profile flags none of its sets, and the first profile's rows are unchanged.
// The first scan is decided per profile: profile A's snapshots do not make profile B's game "scanned".
func TestFullSyncSecondProfileFirstScanFlagsNothing(t *testing.T) {
	repo := testRepository(t)
	profileA := testProfile(t, repo)
	profileB, err := repo.SaveProfile("22222222222222222", "User Two", "")
	if err != nil {
		t.Fatal(err)
	}
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 908, Name: "Shared Game", PlaytimeForever: 10}})
	setGameResponse(fake, 908, []groupFixture{{id: 0}}, []achFixture{{name: "BASE", key: 1, group: 0}}, []int64{1})
	runFullSyncOK(t, repo, fake, profileA)

	setGameResponse(fake, 908,
		[]groupFixture{{id: 0}, {id: 1, name: "Extra"}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "EXTRA_1", key: 2, group: 1}, {name: "EXTRA_2", key: 3, group: 1}},
		[]int64{1})
	runFullSyncOK(t, repo, fake, profileB)

	requireNoNewAchievementsFlag(t, repo, profileB.ID, 908)
	if cards := cardsForApp(allCards(t, repo, profileB.ID), 908); len(cards) != 2 {
		t.Fatalf("profile B cards = %#v, want base and the extra set", cards)
	}
	if state := requireProfileGame(t, repo, profileA.ID, 908, 1); state.Exists {
		t.Fatalf("profile A extra set = %#v, want no entry (A did not sync it)", state)
	}
	if base := requireProfileGame(t, repo, profileA.ID, 908, 0); !base.Exists || !base.IsCompleted || base.NewlyIncomplete {
		t.Fatalf("profile A base = %#v, want completed and not flagged", base)
	}
}

// Documented limitation, pinned: a new set flagged by the syncer is unflagged by a manual toggle round trip, and the
// next sync does not flag it again. MarkGamePreviouslyCompleted recomputes newly_incomplete from completed snapshots
// and the manual flag only. Set then clear leaves manual_was_completed=0 and no completed snapshot, so the flag drops.
// The syncer then sees a stored row whose was_completed is 0, so it has no reason to flag the set again.
func TestNewSetFlagIsClearedByManualToggleRoundTrip(t *testing.T) {
	repo := testRepository(t)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 909, Name: "Toggled Game", PlaytimeForever: 10}})
	setGameResponse(fake, 909, []groupFixture{{id: 0}}, []achFixture{{name: "BASE", key: 1, group: 0}}, []int64{1})
	runFullSyncOK(t, repo, fake, profile)

	incomplete := func() {
		setGameResponse(fake, 909,
			[]groupFixture{{id: 0}, {id: 1, name: "Toggle Set"}},
			[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "TOGGLE_1", key: 2, group: 1}, {name: "TOGGLE_2", key: 3, group: 1}},
			[]int64{1})
	}
	incomplete()
	runFullSyncOK(t, repo, fake, profile)
	if state := requireProfileGame(t, repo, profile.ID, 909, 1); !state.NewlyIncomplete {
		t.Fatalf("set state after sync = %#v, want newly incomplete", state)
	}

	if err := repo.MarkGamePreviouslyCompleted(profile.ID, 909, 1); err != nil {
		t.Fatal(err)
	}
	if err := repo.MarkGamePreviouslyCompleted(profile.ID, 909, 1); err != nil {
		t.Fatal(err)
	}
	if state := requireProfileGame(t, repo, profile.ID, 909, 1); state.NewlyIncomplete || state.ManualWasCompleted {
		t.Fatalf("set state after toggle round trip = %#v, want flag cleared", state)
	}
	requireNoNewAchievementsFlag(t, repo, profile.ID, 909)

	incomplete()
	runFullSyncOK(t, repo, fake, profile)
	if state := requireProfileGame(t, repo, profile.ID, 909, 1); state.NewlyIncomplete {
		t.Fatalf("set state on the next sync = %#v, want not re-flagged (documented limitation)", state)
	}
	requireNoNewAchievementsFlag(t, repo, profile.ID, 909)
}

// The game was scanned, then every set became ineligible (all entries pruned, snapshots kept). A set that appears
// later is still new: the game counts as scanned from its snapshots, not from its pruned profile_games rows.
func TestFullSyncNewSetAfterAllEntriesPrunedIsFlagged(t *testing.T) {
	repo := testRepository(t)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 910, Name: "Pruned Then Back", PlaytimeForever: 10}})
	setGameResponse(fake, 910, []groupFixture{{id: 0}}, []achFixture{{name: "BASE", key: 1, group: 0}}, []int64{1})
	runFullSyncOK(t, repo, fake, profile)

	setGameResponse(fake, 910, []groupFixture{{id: 0, archived: true}}, []achFixture{{name: "BASE", key: 1, group: 0}}, []int64{1})
	runFullSyncOK(t, repo, fake, profile)
	if cards := cardsForApp(allCards(t, repo, profile.ID), 910); len(cards) != 0 {
		t.Fatalf("cards after every set became ineligible = %#v, want all pruned", cards)
	}

	setGameResponse(fake, 910,
		[]groupFixture{{id: 0}, {id: 1, name: "Returns"}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "RET_1", key: 2, group: 1}, {name: "RET_2", key: 3, group: 1}},
		[]int64{1, 2})
	runFullSyncOK(t, repo, fake, profile)
	set := requireProfileGame(t, repo, profile.ID, 910, 1)
	if !set.Exists || !set.NewlyIncomplete {
		t.Fatalf("new set after pruned scan = %#v, want stored and newly incomplete", set)
	}
	if card := setCard(t, repo, profile.ID, 910, 1); !hasTag(card.Tags, "new_achievements_added") {
		t.Fatalf("new set tags = %v, want new_achievements_added", card.Tags)
	}
}

// An unowned DLC set that is not stored is listed with its name, DLC id, counted total and the average global percent
// of its counted achievements (archived ones left out). It gets no profile_games, snapshot or tag rows.
func TestFullSyncUnownedDLCListingRowFields(t *testing.T) {
	paths := testPaths(t)
	repo := openTestRepository(t, paths)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 920, Name: "Listed Fields", PlaytimeForever: 10}})
	fake.gameBody[920] = gameJSON(
		[]groupFixture{{id: 0}, {id: 1, name: "Season Pass", dlc: 9201}},
		[]achFixture{
			{name: "BASE", key: 1, group: 0},
			{name: "DLC_A", key: 2, group: 1, percent: 10},
			{name: "DLC_B", key: 3, group: 1, percent: 30},
			{name: "DLC_OLD", key: 4, group: 1, percent: 90, archived: true},
		},
	)
	fake.userBody[920] = userJSON([]int64{1}, []int64{0})
	runFullSyncOK(t, repo, fake, profile)

	if n := faultInt(t, paths, `select count(*) from profile_unowned_dlc_sets where profile_id=? and appid=920 and groupid=1 and dlcappid=9201 and name='Season Pass' and total_achievements=2`, profile.ID); n != 1 {
		t.Fatalf("listed row fields do not match, count = %d", n)
	}
	if n := faultInt(t, paths, `select cast(round(global_avg_percent*10) as integer) from profile_unowned_dlc_sets where profile_id=? and appid=920`, profile.ID); n != 200 {
		t.Fatalf("listed avg*10 = %d, want 200 (mean of 10 and 30, archived left out)", n)
	}
	if n := faultInt(t, paths, `select count(*) from profile_games where profile_id=? and appid=920 and groupid=1`, profile.ID); n != 0 {
		t.Fatalf("profile_games rows for listed set = %d, want 0", n)
	}
	if n := faultInt(t, paths, `select count(*) from game_snapshots where profile_id=? and appid=920`, profile.ID); n != 1 {
		t.Fatalf("snapshot rows = %d, want only the base game's 1", n)
	}
	if n := faultInt(t, paths, `select count(*) from profile_game_tags where profile_id=? and appid=920 and groupid=1`, profile.ID); n != 0 {
		t.Fatalf("tag rows for listed set = %d, want 0", n)
	}
}

// An empty groups answer does not show which DLC is owned. The listed rows of the app are then kept as they are, and
// nothing is added: the sets are skipped as before.
func TestFullSyncEmptyGroupsKeepsUnownedListing(t *testing.T) {
	paths := testPaths(t)
	repo := openTestRepository(t, paths)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 921, Name: "Empty Groups", PlaytimeForever: 10}})
	fake.gameBody[921] = gameJSON(
		[]groupFixture{{id: 0}, {id: 1, name: "Season Pass", dlc: 9211}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "DLC_1", key: 2, group: 1}, {name: "DLC_2", key: 3, group: 1}},
	)
	fake.userBody[921] = userJSON([]int64{1}, []int64{0})
	runFullSyncOK(t, repo, fake, profile)
	before := faultInt(t, paths, `select count(*) from profile_unowned_dlc_sets where profile_id=? and appid=921 and groupid=1`, profile.ID)
	if before != 1 {
		t.Fatalf("listed rows after first sync = %d, want 1", before)
	}

	fake.userBody[921] = userJSON([]int64{}, []int64{})
	runFullSyncOK(t, repo, fake, profile)
	if n := faultInt(t, paths, `select count(*) from profile_unowned_dlc_sets where profile_id=? and appid=921 and groupid=1`, profile.ID); n != 1 {
		t.Fatalf("listed rows after empty-groups sync = %d, want kept (1)", n)
	}
	if n := faultInt(t, paths, `select count(*) from profile_games where profile_id=? and appid=921 and groupid=1`, profile.ID); n != 0 {
		t.Fatalf("profile_games rows after empty-groups sync = %d, want 0", n)
	}
}

// A first scan with only an unowned DLC set: the game gets its base entry, the set is listed, and nothing is flagged.
func TestFullSyncFirstScanWithOnlyUnownedDLC(t *testing.T) {
	paths := testPaths(t)
	repo := openTestRepository(t, paths)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 922, Name: "Only Unowned", PlaytimeForever: 10}})
	fake.gameBody[922] = gameJSON(
		[]groupFixture{{id: 0}, {id: 1, name: "Season Pass", dlc: 9221}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "DLC_1", key: 2, group: 1}},
	)
	fake.userBody[922] = userJSON([]int64{1}, []int64{0})
	runFullSyncOK(t, repo, fake, profile)

	if cards := cardsForApp(allCards(t, repo, profile.ID), 922); len(cards) != 1 || cards[0].GroupID != 0 || cards[0].NewlyIncomplete {
		t.Fatalf("cards = %#v, want the base entry only, not flagged", cards)
	}
	requireNoNewAchievementsFlag(t, repo, profile.ID, 922)
	if _, ok := discoveryCardByKey(t, repo, profile.ID, "922:1"); !ok {
		t.Fatal("unowned DLC set is not listed in Discovery after the first scan")
	}
}

// The no-achievements path (a game with nothing stored and no achievements now) clears the app's listed rows.
func TestFullSyncNoAchievementsPathClearsUnownedListing(t *testing.T) {
	paths := testPaths(t)
	repo := openTestRepository(t, paths)
	profile := testProfile(t, repo)
	if err := repo.SaveGameSync(repository.GameSyncUpdate{
		ProfileID: profile.ID, AppID: 923, Name: "Now Empty", PlaytimeForever: 10, HasAchievements: false,
		AchievementStatus: "no_achievements", SyncedAt: "2026-01-01T00:00:00Z",
		UnownedSets:      []repository.UnownedSetUpdate{{GroupID: 1, DLCAppID: 9231, Name: "Old Pack", TotalAchievements: 2}},
		UnownedSetsKnown: true,
	}); err != nil {
		t.Fatal(err)
	}
	if n := faultInt(t, paths, `select count(*) from profile_unowned_dlc_sets where profile_id=? and appid=923`, profile.ID); n != 1 {
		t.Fatalf("seeded listed rows = %d, want 1", n)
	}
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 923, Name: "Now Empty", PlaytimeForever: 10}})
	fake.gameBody[923] = gameJSON(nil, nil)
	runFullSyncOK(t, repo, fake, profile)

	if n := faultInt(t, paths, `select count(*) from profile_unowned_dlc_sets where profile_id=? and appid=923`, profile.ID); n != 0 {
		t.Fatalf("listed rows after no-achievements sync = %d, want 0", n)
	}
}

// The legacy path writes one group-0 entry and so clears the app's listed rows (it has no ownership answer for DLC).
func TestFullSyncLegacyPathClearsUnownedListing(t *testing.T) {
	paths := testPaths(t)
	repo := openTestRepository(t, paths)
	profile := testProfile(t, repo)
	if err := repo.SaveGameSync(repository.GameSyncUpdate{
		ProfileID: profile.ID, AppID: 924, Name: "Legacy Listing", PlaytimeForever: 10, HasAchievements: true,
		AchievementStatus: "ok", SyncedAt: "2026-01-01T00:00:00Z",
		UnownedSets:      []repository.UnownedSetUpdate{{GroupID: 1, DLCAppID: 9241, Name: "Old Pack", TotalAchievements: 2}},
		UnownedSetsKnown: true,
	}); err != nil {
		t.Fatal(err)
	}
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 924, Name: "Legacy Listing", PlaytimeForever: 10}})
	fake.schema[924] = []string{"ACH_ONE"}
	fake.player[924] = map[string]bool{"ACH_ONE": true}
	fake.global[924] = map[string]float64{"ACH_ONE": 50}
	fake.gameFailure[924] = gameFailure{status: http.StatusNotFound}
	runFullSyncOK(t, repo, fake, profile)

	if n := faultInt(t, paths, `select count(*) from profile_unowned_dlc_sets where profile_id=? and appid=924`, profile.ID); n != 0 {
		t.Fatalf("listed rows after legacy sync = %d, want 0", n)
	}
	if state := requireProfileGame(t, repo, profile.ID, 924, 0); !state.Exists {
		t.Fatalf("legacy base entry = %#v, want stored", state)
	}
}

// Regression: a transient empty groups answer does not flip a stored owned DLC set to dlc_not_owned. The set has no
// unlocks, so only the group answer shows it owned; without that answer it stays in Not completed, out of Discovery.
func TestFullSyncEmptyGroupsKeepsStoredOwnedDLCSet(t *testing.T) {
	paths := testPaths(t)
	repo := openTestRepository(t, paths)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 930, Name: "Owned Empty Set", PlaytimeForever: 10}})
	fake.gameBody[930] = gameJSON(
		[]groupFixture{{id: 0}, {id: 1, name: "Season Pass", dlc: 9301}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "DLC_1", key: 2, group: 1}},
	)
	fake.userBody[930] = userJSON([]int64{1}, []int64{0, 1})
	runFullSyncOK(t, repo, fake, profile)
	if set := requireProfileGame(t, repo, profile.ID, 930, 1); !set.Exists || set.DLCNotOwned {
		t.Fatalf("owned DLC set = %#v, want stored and not dlc_not_owned", set)
	}

	fake.userBody[930] = userJSON([]int64{}, []int64{})
	runFullSyncOK(t, repo, fake, profile)
	set := requireProfileGame(t, repo, profile.ID, 930, 1)
	if !set.Exists || set.DLCNotOwned {
		t.Fatalf("DLC set after empty groups = %#v, want stored and not dlc_not_owned", set)
	}
	if n := faultInt(t, paths, `select dlc_not_owned from profile_games where profile_id=? and appid=930 and groupid=1`, profile.ID); n != 0 {
		t.Fatalf("stored dlc_not_owned after empty groups = %d, want 0", n)
	}
	if card := setCard(t, repo, profile.ID, 930, 1); card.DLCNotOwned {
		t.Fatalf("card after empty groups = %#v, want owned", card)
	}
	suggestions, err := repo.GameCards(profile.ID, "suggestions")
	if err != nil {
		t.Fatal(err)
	}
	if len(cardsForApp(suggestions, 930)) != 2 {
		t.Fatalf("suggestions for app 930 = %#v, want base and DLC set", cardsForApp(suggestions, 930))
	}
	if _, ok := discoveryCardByKey(t, repo, profile.ID, "930:1"); ok {
		t.Fatal("owned DLC set listed in Discovery after empty groups")
	}
}

// A DLC-bound set with no countable achievement (all archived, or none), not owned, lists nothing: no listed row, no
// entry, so Discovery has nothing to show for it.
func TestFullSyncUnownedDLCSetWithoutCountableAchievementsListsNothing(t *testing.T) {
	cases := map[string][]achFixture{
		"all archived":    {{name: "OLD_1", key: 2, group: 1, archived: true}},
		"no achievements": nil,
	}
	for name, setAchievements := range cases {
		t.Run(name, func(t *testing.T) {
			paths := testPaths(t)
			repo := openTestRepository(t, paths)
			profile := testProfile(t, repo)
			fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 935, Name: "Empty Unowned Set", PlaytimeForever: 10}})
			fake.gameBody[935] = gameJSON(
				[]groupFixture{{id: 0}, {id: 1, name: "Season Pass", dlc: 9351}},
				append([]achFixture{{name: "BASE", key: 1, group: 0}}, setAchievements...),
			)
			fake.userBody[935] = userJSON([]int64{1}, []int64{0})
			runFullSyncOK(t, repo, fake, profile)

			if n := faultInt(t, paths, `select count(*) from profile_unowned_dlc_sets where profile_id=? and appid=935`, profile.ID); n != 0 {
				t.Fatalf("listed rows = %d, want 0", n)
			}
			if state := requireProfileGame(t, repo, profile.ID, 935, 1); state.Exists {
				t.Fatalf("set state = %#v, want no entry", state)
			}
			if _, ok := discoveryCardByKey(t, repo, profile.ID, "935:1"); ok {
				t.Fatal("set without countable achievements listed in Discovery")
			}
		})
	}
}
