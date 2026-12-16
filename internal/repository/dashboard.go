package repository

import (
	"cmp"
	"database/sql"
	"slices"
	"sort"
	"strings"
)

// entryBaseFromSQL joins one profile entry with its game, set catalog row, manual flags and the profile's
// owned-game facts (po: playtime, purchased and vetted flags). po is left-joined, so an entry with no po row
// reads as zero playtime, not purchased and vetted (coalesce in the select lists).
const entryBaseFromSQL = `from profile_games pg
		join games g on g.appid=pg.appid
		left join game_sets gs on gs.appid=pg.appid and gs.groupid=pg.groupid
		left join profile_game_flags f on f.profile_id=pg.profile_id and f.appid=pg.appid and f.groupid=pg.groupid
		left join profile_owned_games po on po.profile_id=pg.profile_id and po.appid=pg.appid`

const coverJoinSQL = `left join cover_images ci on ci.image_appid=` + effectiveCoverAppIDSQL

// Dashboard reads the four card lists from one loadGameCards pass, so they always agree with each other: a sync
// commit cannot land between the list passes, which the old four GameCards reads allowed. Summary and
// LatestSyncRun are separate reads (no read transaction), so they can still be a moment apart from the cards, and
// the tags read in loadGameCards is a separate statement from the cards read.
// Discovery is read by its own statement (discoveryCardsSQL) after the cards: it does not share that pass, so a sync
// commit between the two reads can show in one and not the other.
// The lists are read-only once Dashboard returns. A card that appears in two lists shares its Tags slice and
// pointer fields with the other copy.
func (r *Repository) Dashboard(profileID int64) (Dashboard, error) {
	summary, err := r.Summary(profileID)
	if err != nil {
		return Dashboard{}, err
	}
	latest, err := r.LatestSyncRun(profileID)
	if err != nil {
		return Dashboard{}, err
	}
	cards, err := r.loadGameCards(profileID)
	if err != nil {
		return Dashboard{}, err
	}
	discovery, err := r.loadDiscoveryCards(profileID)
	if err != nil {
		return Dashboard{}, err
	}
	return Dashboard{
		Summary:       summary,
		LatestSyncRun: latest,
		Suggestions:   filterSorted(cards, "suggestions"),
		Completed:     filterSorted(cards, "completed"),
		Warnings:      filterSorted(cards, "warnings"),
		Disabled:      filterSorted(cards, "disabled"),
		Discovery:     sortedDiscovery(discovery),
	}, nil
}

// discoveryCardsSQL reads the unowned DLC sets of a profile: the listed ones (profile_unowned_dlc_sets) and the stored
// entries flagged dlc_not_owned. Bound: profile id (listed rows), profile id (stored entries), then the JSON array of
// app ids the sync treats as fully disabled (DisabledProfileGameIDs). Only apps the profile owns are read (po). A set
// whose own entry flag is disabled is left out (the flag is per entry, as in the other lists), and so is every set of
// an app in the disabled array. Rows are not deleted, so re-enabling restores them. A listed row whose set is also a
// stored entry is left out of the listed branch, so a set appears once. The completed count is the app's completed
// owned entries (base and DLC sets, disabled ones included), not a ratio.
// The cover CASE mirrors effectiveCoverAppIDSQL (repository.go): the DLC's cached cover when present, otherwise the
// game's. Keep the two in step.
const discoveryCardsSQL = `with discovery as (
		select u.profile_id, u.appid, u.groupid, u.name as set_name, u.dlcappid, u.total_achievements, u.global_avg_percent
		from profile_unowned_dlc_sets u
		where u.profile_id=? and not exists (select 1 from profile_games p where p.profile_id=u.profile_id and p.appid=u.appid and p.groupid=u.groupid)
		union all
		select pg.profile_id, pg.appid, pg.groupid, coalesce(gs.name,''), coalesce(gs.dlcappid,0), pg.total_achievements, pg.missing_avg_unlock
		from profile_games pg left join game_sets gs on gs.appid=pg.appid and gs.groupid=pg.groupid
		where pg.profile_id=? and pg.dlc_not_owned=1
	)
	select d.appid, d.groupid, d.set_name, g.name, d.dlcappid, coalesce(po.playtime_forever,0), d.total_achievements, d.global_avg_percent,
		(select count(*) from profile_games c where c.profile_id=d.profile_id and c.appid=d.appid and c.dlc_not_owned=0 and c.is_completed=1),
		coalesce(ci.image_appid,0), coalesce(ci.kind,''), coalesce(ci.file_name,''), coalesce(ci.cached,0), ci.downloaded_at,
		coalesce(f.not_interested,0)
	from discovery d
		join games g on g.appid=d.appid
		join profile_owned_games po on po.profile_id=d.profile_id and po.appid=d.appid
		left join profile_game_flags f on f.profile_id=d.profile_id and f.appid=d.appid and f.groupid=d.groupid
		left join cover_images ci on ci.image_appid=(case when d.dlcappid<>0 and exists (
			select 1 from cover_images own where own.image_appid=d.dlcappid and own.cached=1
		) then d.dlcappid else d.appid end)
	where coalesce(f.disabled,0)=0 and d.total_achievements<>0 and d.appid not in (select value from json_each(?))`

// loadDiscoveryCards reads the profile's unowned DLC sets, unsorted. The disabled app ids come from
// DisabledProfileGameIDs, the same rule the sync uses to skip apps, so both lists agree.
func (r *Repository) loadDiscoveryCards(profileID int64) ([]DiscoveryCard, error) {
	disabled, err := r.DisabledProfileGameIDs(profileID)
	if err != nil {
		return nil, err
	}
	disabledIDs := make([]int64, 0, len(disabled))
	for appID := range disabled {
		disabledIDs = append(disabledIDs, appID)
	}
	slices.Sort(disabledIDs)
	disabledJSON, err := int64sJSON(disabledIDs)
	if err != nil {
		return nil, err
	}
	rows, err := r.db.Query(discoveryCardsSQL, profileID, profileID, disabledJSON)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cards []DiscoveryCard
	for rows.Next() {
		var c DiscoveryCard
		var setName, gameName string
		var avg sql.NullFloat64
		var coverImageAppID int64
		var coverKind, coverFileName string
		var cached int
		var coverDownloadedAt sql.NullString
		var notInterested int
		if err := rows.Scan(&c.AppID, &c.GroupID, &setName, &gameName, &c.DLCAppID, &c.PlaytimeForever, &c.TotalAchievements, &avg,
			&c.CompletedSets, &coverImageAppID, &coverKind, &coverFileName, &cached, &coverDownloadedAt, &notInterested); err != nil {
			return nil, err
		}
		c.NotInterested = notInterested == 1
		c.GameName = gameName
		c.SetName = setName
		c.Name = DisplayName(gameName, setName, c.GroupID)
		c.EntryKey = EntryKey(c.AppID, c.GroupID)
		c.GlobalAvgPercent = floatPtr(avg)
		c.CoverKind = coverKind
		c.CoverURL = coverURL(coverImageAppID, coverFileName, cached == 1, coverDownloadedAt)
		cards = append(cards, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return cards, nil
}

// sortedDiscovery sorts the freshly loaded Discovery cards in place and returns them, or nil when there are none
// (JSON null, as the other lists). Order: not-interested sets last, then completed sets, then playtime, then global
// average (nil last), all descending; then name and entry key ascending (lessByName).
func sortedDiscovery(cards []DiscoveryCard) []DiscoveryCard {
	if len(cards) == 0 {
		return nil
	}
	slices.SortFunc(cards, compareDiscovery)
	return cards
}

func compareDiscovery(a, b DiscoveryCard) int {
	// Not-interested sets go after all others (false before true); the rest of the order applies within each part.
	switch {
	case !a.NotInterested && b.NotInterested:
		return -1
	case a.NotInterested && !b.NotInterested:
		return 1
	}
	if c := cmp.Compare(b.CompletedSets, a.CompletedSets); c != 0 {
		return c
	}
	if c := cmp.Compare(b.PlaytimeForever, a.PlaytimeForever); c != 0 {
		return c
	}
	switch {
	case a.GlobalAvgPercent == nil && b.GlobalAvgPercent != nil:
		return 1
	case a.GlobalAvgPercent != nil && b.GlobalAvgPercent == nil:
		return -1
	case a.GlobalAvgPercent != nil:
		if c := cmp.Compare(*b.GlobalAvgPercent, *a.GlobalAvgPercent); c != 0 {
			return c
		}
	}
	if lessNameKey(a.Name, a.EntryKey, b.Name, b.EntryKey) {
		return -1
	}
	if lessNameKey(b.Name, b.EntryKey, a.Name, a.EntryKey) {
		return 1
	}
	return 0
}

// Summary counts entries and games for one profile only. CompletedSetsCount counts completed enabled entries
// (a game's base set and each completed DLC set count separately). CompletedGamesCount counts distinct apps
// whose enabled base entry (groupid 0) is completed, so a completed DLC set alone does not make its game
// completed. OwnedGamesCount, GamesWithAchievementsCount and PurchasedGamesCount count distinct enabled apps.
// PurchasedGamesCount reads the profile's own purchased flag (profile_owned_games), so each profile counts its
// own purchases.
// CompletedSetsVettedCount and CompletedGamesVettedCount apply the same filters to the vetted subset: entries
// whose app is in the profile's vetted list (profile_owned_games.vetted=1). They are at most the matching totals.
// Newly-incomplete counts enabled owned entries (a DLC set the profile does not own keeps its stored flag but is not
// counted). Unlocked/available sums are per entry; entries partition an app's
// achievements, so totals are not double counted. Entries of DLC the profile does not own are left out of
// the unlocked/available sums, so the overall percentage reflects owned content only.
// A DLC/named set follows its base app's vetted state (it shares the base app's profile_owned_games row).
func (r *Repository) Summary(profileID int64) (Summary, error) {
	var s Summary
	row := r.db.QueryRow(`select
		coalesce(sum(case when pg.is_completed=1 and coalesce(f.disabled,0)=0 then 1 else 0 end),0),
		coalesce(count(distinct case when pg.groupid=0 and pg.is_completed=1 and coalesce(f.disabled,0)=0 then pg.appid end),0),
		coalesce(count(distinct case when coalesce(f.disabled,0)=0 and coalesce(po.purchased,0)=1 then pg.appid end),0),
		coalesce(sum(case when coalesce(f.disabled,0)=0 and pg.dlc_not_owned=0 then pg.unlocked_achievements else 0 end),0),
		coalesce(count(distinct case when coalesce(f.disabled,0)=0 then pg.appid end),0),
		coalesce(count(distinct case when coalesce(f.disabled,0)=0 and g.has_achievements=1 then pg.appid end),0),
		coalesce(sum(case when coalesce(f.disabled,0)=0 and pg.dlc_not_owned=0 then pg.unlocked_achievements else 0 end),0),
		coalesce(sum(case when coalesce(f.disabled,0)=0 and pg.dlc_not_owned=0 then pg.total_achievements else 0 end),0),
		coalesce(sum(case when coalesce(f.disabled,0)=0 and pg.newly_incomplete=1 and pg.dlc_not_owned=0 then 1 else 0 end),0),
		coalesce(sum(case when pg.is_completed=1 and coalesce(f.disabled,0)=0 and coalesce(po.vetted,1)=1 then 1 else 0 end),0),
		coalesce(count(distinct case when pg.groupid=0 and pg.is_completed=1 and coalesce(f.disabled,0)=0 and coalesce(po.vetted,1)=1 then pg.appid end),0)
		`+entryBaseFromSQL+` where pg.profile_id=?`, profileID)
	if err := row.Scan(&s.CompletedSetsCount, &s.CompletedGamesCount, &s.PurchasedGamesCount, &s.TotalUnlockedCount, &s.OwnedGamesCount, &s.GamesWithAchievementsCount, &s.TotalAchievementsUnlocked, &s.TotalAchievementsAvailable, &s.NewlyIncompleteGamesCount, &s.CompletedSetsVettedCount, &s.CompletedGamesVettedCount); err != nil {
		return s, err
	}
	if s.TotalAchievementsAvailable > 0 {
		s.OverallCompletionPercentage = float64(s.TotalAchievementsUnlocked) / float64(s.TotalAchievementsAvailable) * 100
	}
	return s, nil
}

// GameCards returns the cards of one dashboard list (filter: suggestions, completed, warnings or disabled; any
// other value means suggestions), sorted for display.
func (r *Repository) GameCards(profileID int64, filter string) ([]GameCard, error) {
	cards, err := r.loadGameCards(profileID)
	if err != nil {
		return nil, err
	}
	return filterSorted(cards, filter), nil
}

// loadGameCards reads every entry of the profile with its tags, unfiltered and unsorted. profileGameTags runs
// to completion (rows closed) before the cards query opens: the pool has one connection, so a nested query
// while a cursor is open would deadlock.
func (r *Repository) loadGameCards(profileID int64) ([]GameCard, error) {
	tagMap, err := r.profileGameTags(profileID)
	if err != nil {
		return nil, err
	}
	rows, err := r.db.Query(`select pg.appid, pg.groupid, g.name, coalesce(gs.name,''), coalesce(gs.dlcappid,0), coalesce(po.playtime_forever,0),
		coalesce(ci.image_appid,0), coalesce(ci.kind,''), coalesce(ci.file_name,''), coalesce(ci.cached,0), ci.downloaded_at,
		g.has_achievements, g.achievement_status,
		pg.total_achievements, pg.unlocked_achievements, pg.completion_percent, pg.missing_avg_unlock, pg.suggestion_score, pg.is_completed, pg.was_completed, pg.newly_incomplete, pg.sync_warning, pg.last_error, pg.last_error_at, pg.last_synced_at,
		coalesce(f.manual_was_completed,0), coalesce(f.missing_achievements_in_dlc,0), coalesce(f.not_interested,0), coalesce(f.disabled,0), f.disabled_reason, pg.dlc_not_owned, coalesce(po.vetted,1)
		`+entryBaseFromSQL+`
		`+coverJoinSQL+`
		where pg.profile_id=?`, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cards []GameCard
	for rows.Next() {
		c, err := scanGameCard(rows, tagMap)
		if err != nil {
			return nil, err
		}
		cards = append(cards, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return cards, nil
}

// filterSorted returns the cards of one list in display order. The result is nil when no card matches (it
// marshals to JSON null, as before). Each call builds its own slice, so lists do not share a backing array.
func filterSorted(cards []GameCard, filter string) []GameCard {
	var list []GameCard
	for _, c := range cards {
		if includeGameCard(c, filter) {
			list = append(list, c)
		}
	}
	sortGameCards(list, filter)
	return list
}

type gameCardScanner interface {
	Scan(dest ...any) error
}

func scanGameCard(scanner gameCardScanner, tagMap map[entryRef][]string) (GameCard, error) {
	var c GameCard
	var coverImageAppID int64
	var coverKind, coverFileName string
	var coverCached bool
	var coverDownloadedAt, lastErr, lastErrAt, lastSynced, flagDisabledReason sql.NullString
	var setName string
	var missing, score sql.NullFloat64
	var has, completed, was, newly, warning, manual, dlc, notInterested, flagDisabled, dlcNotOwned, vetted int
	if err := scanner.Scan(&c.AppID, &c.GroupID, &c.Name, &setName, &c.DLCAppID, &c.PlaytimeForever,
		&coverImageAppID, &coverKind, &coverFileName, &coverCached, &coverDownloadedAt,
		&has, &c.AchievementStatus, &c.TotalAchievements, &c.UnlockedAchievements, &c.CompletionPercent, &missing, &score, &completed, &was, &newly, &warning, &lastErr, &lastErrAt, &lastSynced,
		&manual, &dlc, &notInterested, &flagDisabled, &flagDisabledReason, &dlcNotOwned, &vetted); err != nil {
		return GameCard{}, err
	}
	applyGameCardScalars(&c, has, completed, was, newly, warning, manual, dlc, notInterested, flagDisabled)
	c.DLCNotOwned = dlcNotOwned == 1
	c.Unvetted = vetted == 0
	c.EntryKey = EntryKey(c.AppID, c.GroupID)
	c.IsSet = c.GroupID != 0
	if c.IsSet {
		c.SetName = setName
	}
	c.Name = DisplayName(c.Name, setName, c.GroupID)
	c.CoverKind = coverKind
	c.CoverURL = coverURL(coverImageAppID, coverFileName, coverCached, coverDownloadedAt)
	c.MissingAvgUnlock = floatPtr(missing)
	c.SuggestionScore = floatPtr(score)
	c.LastError = stringPtr(lastErr)
	c.LastErrorAt = stringPtr(lastErrAt)
	c.LastSyncedAt = stringPtr(lastSynced)
	c.Tags = tagMap[entryRef{AppID: c.AppID, GroupID: c.GroupID}]
	applyDisabledReason(&c, flagDisabledReason)
	return c, nil
}

func applyGameCardScalars(c *GameCard, has, completed, was, newly, warning, manual, dlc, notInterested, flagDisabled int) {
	c.HasAchievements = has == 1
	c.IsCompleted = completed == 1
	c.WasCompleted = was == 1
	c.NewlyIncomplete = newly == 1
	c.SyncWarning = warning == 1
	c.ManualWasCompleted = manual == 1
	c.MissingDLC = dlc == 1
	c.NotInterested = notInterested == 1
	c.Disabled = flagDisabled == 1
}

func applyDisabledReason(c *GameCard, reason sql.NullString) {
	if !reason.Valid {
		return
	}
	c.DisabledReason = stringPtr(reason)
	c.ManualDisabled = c.Disabled && reason.String == "manual"
}

func includeGameCard(c GameCard, filter string) bool {
	switch filter {
	case "completed":
		return isActiveCompleted(c)
	case "warnings":
		return isActiveWarning(c)
	case "disabled":
		return c.Disabled
	default:
		return isSuggestionCard(c)
	}
}

func isActiveCompleted(c GameCard) bool {
	return !c.Disabled && c.IsCompleted
}

func isActiveWarning(c GameCard) bool {
	return !c.Disabled && c.SyncWarning
}

// isSuggestionCard reports whether a card is in the Not completed view. A DLC set the profile does not own is left
// out: it is listed in Discovery instead.
func isSuggestionCard(c GameCard) bool {
	return !c.Disabled && !c.IsCompleted && !c.DLCNotOwned
}

func (r *Repository) ProfileGame(profileID, appID, groupID int64) (ProfileGameState, error) {
	row := r.db.QueryRow(`select pg.total_achievements, pg.unlocked_achievements, pg.completion_percent, pg.missing_avg_unlock, pg.suggestion_score, pg.is_completed, pg.was_completed, pg.newly_incomplete, pg.sync_warning, pg.last_synced_at,
		coalesce(f.manual_was_completed,0), coalesce(f.missing_achievements_in_dlc,0), coalesce(f.disabled,0), pg.dlc_not_owned, coalesce(f.not_interested,0)
		from profile_games pg left join profile_game_flags f on f.profile_id=pg.profile_id and f.appid=pg.appid and f.groupid=pg.groupid
		where pg.profile_id=? and pg.appid=? and pg.groupid=?`, profileID, appID, groupID)
	var state ProfileGameState
	var missing, score sql.NullFloat64
	var last sql.NullString
	var completed, was, newly, warning, manual, dlc, disabled, dlcNotOwned, notInterested int
	err := row.Scan(&state.TotalAchievements, &state.UnlockedAchievements, &state.CompletionPercent, &missing, &score, &completed, &was, &newly, &warning, &last, &manual, &dlc, &disabled, &dlcNotOwned, &notInterested)
	if err == sql.ErrNoRows {
		return r.profileGameHistory(profileID, appID, groupID)
	}
	if err != nil {
		return ProfileGameState{}, err
	}
	state.Exists = true
	state.MissingAvgUnlock = floatPtr(missing)
	state.SuggestionScore = floatPtr(score)
	state.IsCompleted = completed == 1
	state.WasCompleted = was == 1
	state.NewlyIncomplete = newly == 1
	state.SyncWarning = warning == 1
	state.LastSyncedAt = stringPtr(last)
	state.ManualWasCompleted = manual == 1
	state.MissingDLC = dlc == 1
	state.Disabled = disabled == 1
	state.DLCNotOwned = dlcNotOwned == 1
	state.NotInterested = notInterested == 1
	return state, nil
}

// profileGameHistory is the state of an entry without a profile_games row (its set was pruned, or never synced).
// Manual flags are kept by pruning, so they are read from profile_game_flags; was_completed falls back to earlier
// snapshots, mirroring how MarkGamePreviouslyCompleted derives it. HasHistory is true when any snapshot exists for
// the entry. Exists stays false.
func (r *Repository) profileGameHistory(profileID, appID, groupID int64) (ProfileGameState, error) {
	var manual, dlc, disabled, notInterested, snapshotCompleted, snapshotSeen int
	err := r.db.QueryRow(`select coalesce(f.manual_was_completed,0), coalesce(f.missing_achievements_in_dlc,0), coalesce(f.disabled,0), coalesce(f.not_interested,0),
		exists(select 1 from game_snapshots s where s.profile_id=? and s.appid=? and s.groupid=? and s.is_completed=1),
		exists(select 1 from game_snapshots h where h.profile_id=? and h.appid=? and h.groupid=?)
		from (select 1) x
		left join profile_game_flags f on f.profile_id=? and f.appid=? and f.groupid=?`,
		profileID, appID, groupID, profileID, appID, groupID, profileID, appID, groupID).Scan(&manual, &dlc, &disabled, &notInterested, &snapshotCompleted, &snapshotSeen)
	if err != nil {
		return ProfileGameState{}, err
	}
	return ProfileGameState{
		WasCompleted:       snapshotCompleted == 1 || manual == 1,
		ManualWasCompleted: manual == 1,
		MissingDLC:         dlc == 1,
		NotInterested:      notInterested == 1,
		Disabled:           disabled == 1,
		HasHistory:         snapshotSeen == 1,
	}, nil
}

// DisabledProfileGameIDs returns app ids the sync should skip: apps whose profile entries all have a disabled flag.
// An app with some enabled set stays synced so its enabled sets keep updating. A disabled flag with no profile_games
// row for the app does not skip it (orphan flag), except not_owned flags, which keep excluding the app as before.
func (r *Repository) DisabledProfileGameIDs(profileID int64) (map[int64]bool, error) {
	rows, err := r.db.Query(`select distinct f.appid from profile_game_flags f
		where f.profile_id=? and f.disabled=1
		and (f.disabled_reason='not_owned' or exists (
			select 1 from profile_games pg0 where pg0.profile_id=f.profile_id and pg0.appid=f.appid
		))
		and not exists (
			select 1 from profile_games pg
			where pg.profile_id=f.profile_id and pg.appid=f.appid
			and not exists (
				select 1 from profile_game_flags f2
				where f2.profile_id=pg.profile_id and f2.appid=pg.appid and f2.groupid=pg.groupid and f2.disabled=1
			)
		)`, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	disabled := make(map[int64]bool)
	for rows.Next() {
		var appID int64
		if err := rows.Scan(&appID); err != nil {
			return nil, err
		}
		disabled[appID] = true
	}
	return disabled, rows.Err()
}

func sortGameCards(cards []GameCard, filter string) {
	sort.SliceStable(cards, func(i, j int) bool {
		a, b := cards[i], cards[j]
		if filter == "completed" || filter == "warnings" || filter == "disabled" {
			return lessByName(a, b)
		}
		categoryA := suggestionCategory(a)
		categoryB := suggestionCategory(b)
		if categoryA != categoryB {
			return categoryA < categoryB
		}
		if categoryA == suggestionCandidate {
			if a.NewlyIncomplete != b.NewlyIncomplete {
				return a.NewlyIncomplete
			}
			if a.NewlyIncomplete && b.NewlyIncomplete {
				missingA := a.TotalAchievements - a.UnlockedAchievements
				missingB := b.TotalAchievements - b.UnlockedAchievements
				if missingA != missingB {
					return missingA < missingB
				}
				if a.CompletionPercent != b.CompletionPercent {
					return a.CompletionPercent > b.CompletionPercent
				}
				return lessByName(a, b)
			}
		}
		if categoryA == suggestionNoAchievements {
			return lessByName(a, b)
		}
		av, bv := 0.0, 0.0
		if a.SuggestionScore != nil {
			av = *a.SuggestionScore
		}
		if b.SuggestionScore != nil {
			bv = *b.SuggestionScore
		}
		if av != bv {
			return av > bv
		}
		return lessByName(a, b)
	})
}

// lessByName orders by display name, then entryKey as a stable tie-breaker.
func lessByName(a, b GameCard) bool {
	return lessNameKey(a.Name, a.EntryKey, b.Name, b.EntryKey)
}

// lessNameKey is the name order of lessByName, shared with the Discovery sort (compareDiscovery).
func lessNameKey(nameA, keyA, nameB, keyB string) bool {
	na, nb := strings.ToLower(nameA), strings.ToLower(nameB)
	if na != nb {
		return na < nb
	}
	return keyA < keyB
}

// Not completed groups in display order. Candidates sort by score (with new-achievement games first). No-achievements
// cards sort by name only. Flagged DLC-missing and not-interested cards sort by score, after the candidates: the
// DLC-missing group first, then the not-interested group. Cards of DLC the profile does not own are not in this view
// (see isSuggestionCard).
const (
	suggestionCandidate      = 0
	suggestionDLCFlagged     = 1
	suggestionNotInterested  = 2
	suggestionNoAchievements = 3
)

// suggestionCategory places a Not completed card in its group. A card with no achievements stays in the
// no-achievements group even when it is flagged DLC-missing or not-interested. A card with both flags is in the
// not-interested group.
func suggestionCategory(c GameCard) int {
	if c.TotalAchievements == 0 {
		return suggestionNoAchievements
	}
	if c.NotInterested {
		return suggestionNotInterested
	}
	if c.MissingDLC {
		return suggestionDLCFlagged
	}
	return suggestionCandidate
}
