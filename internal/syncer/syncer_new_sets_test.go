package syncer

import (
	"testing"

	"github.com/gjrud/steam-achievement-tracker/internal/repository"
	"github.com/gjrud/steam-achievement-tracker/internal/steam"
)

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

// A new DLC set the profile does not own is flagged too: the flag follows the set's achievements, not ownership.
// Pinned by design (see docs/syncer.md); the card also carries dlc_not_owned.
func TestFullSyncNewDLCSetNotOwnedIsFlagged(t *testing.T) {
	repo := testRepository(t)
	profile := testProfile(t, repo)
	fake := newFakeSteamServer(t, []steam.OwnedGame{{AppID: 907, Name: "Unowned DLC", PlaytimeForever: 10}})
	setGameResponse(fake, 907, []groupFixture{{id: 0}}, []achFixture{{name: "BASE", key: 1, group: 0}}, []int64{1})
	runFullSyncOK(t, repo, fake, profile)

	fake.gameBody[907] = gameJSON(
		[]groupFixture{{id: 0}, {id: 1, name: "Season Pass", dlc: 9071}},
		[]achFixture{{name: "BASE", key: 1, group: 0}, {name: "DLC_1", key: 2, group: 1}, {name: "DLC_2", key: 3, group: 1}},
	)
	fake.userBody[907] = userJSON([]int64{1}, []int64{0})
	runFullSyncOK(t, repo, fake, profile)

	set := requireProfileGame(t, repo, profile.ID, 907, 1)
	if !set.Exists || !set.NewlyIncomplete {
		t.Fatalf("unowned new DLC set state = %#v, want stored and newly incomplete", set)
	}
	card := setCard(t, repo, profile.ID, 907, 1)
	if !card.DLCNotOwned || !hasTag(card.Tags, "new_achievements_added") || !hasTag(card.Tags, "dlc_not_owned") {
		t.Fatalf("unowned new DLC set tags = %v, want new_achievements_added and dlc_not_owned", card.Tags)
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
