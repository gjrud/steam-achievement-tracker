package syncer

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/gjrud/steam-achievement-tracker/internal/images"
	"github.com/gjrud/steam-achievement-tracker/internal/redact"
	"github.com/gjrud/steam-achievement-tracker/internal/repository"
	"github.com/gjrud/steam-achievement-tracker/internal/steam"
	"github.com/gjrud/steam-achievement-tracker/internal/usererr"
)

type Service struct {
	Repo   *repository.Repository
	Steam  *steam.Client
	Images *images.Cache
	// OnChange, when set, is called after every sync state write: run start, each progress write and the final
	// status write, whether or not the write succeeded. It is called from the sync and worker goroutines, so it must
	// be goroutine-safe. It is never called while a fullSyncRun lock is held.
	OnChange func()
	// ProgressInterval is the minimum time between two per-game progress writes of a run, and so between two
	// progress OnChange calls. Zero means defaultProgressInterval (500 ms). Negative means no throttling: every
	// finished game writes (tests use this). The first progress write of a run is never throttled. An update that
	// is throttled is written by a trailing flush once the workers are done.
	ProgressInterval time.Duration
	// now is the throttle clock. Nil means time.Now. Tests set it to drive time without sleeping.
	now func() time.Time
}

// defaultProgressInterval is the zero-value Service.ProgressInterval.
const defaultProgressInterval = 500 * time.Millisecond

// changed reports a sync state change to OnChange. It is nil-safe.
func (s *Service) changed() {
	if s.OnChange != nil {
		s.OnChange()
	}
}

// progressInterval returns the effective throttle interval (negative: no throttling).
func (s *Service) progressInterval() time.Duration {
	if s.ProgressInterval == 0 {
		return defaultProgressInterval
	}
	return s.ProgressInterval
}

// clock returns the time for the progress throttle.
func (s *Service) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

type Result struct {
	GamesTotal  int
	GamesSynced int
	GamesFailed int
	Status      string
	Error       *string
}

type fullSyncRun struct {
	s       *Service
	profile repository.Profile
	runID   int64
	result  Result
	// mu guards result (the counters). It is held only for in-memory work: never across DB I/O or OnChange.
	mu sync.Mutex

	// progressMu orders progress decisions and their writes. Under it the run decides whether a write is due, then
	// takes the counter snapshot (under mu) and writes, so the row receives writes in decision order and each write
	// holds the latest counts. It is taken before mu, never while mu is held. OnChange is called after it is released.
	progressMu sync.Mutex
	// progressDirty: an update was skipped by the throttle and not written since.
	progressDirty bool
	// progressWrote: a progress write was attempted (the first write of a run is never throttled).
	progressWrote bool
	// lastProgress is the clock time of the last progress write attempt.
	lastProgress time.Time
}

// FullSync runs one sync of the profile's library. A panic in the run ends it as failed (its stored error is the
// generic sentence; the panic is logged). A panic inside one game is recovered per game (see syncGameSafely) and
// does not reach this function.
func (s *Service) FullSync(ctx context.Context, profile repository.Profile) (result Result, err error) {
	var run *fullSyncRun
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		log.Printf("sync run panic: %s", panicStackText(p))
		err = newPanicError(p)
		if run == nil {
			// No run row exists yet: nothing to finish, so the caller gets the error and the generic sentence.
			text := steam.UserMessage(err)
			result = Result{Status: "failed", Error: &text}
			return
		}
		result, err = run.fail(err)
	}()
	runID, err := s.Repo.StartSyncRun(profile.ID)
	if err != nil {
		return Result{}, err
	}
	s.changed()
	run = &fullSyncRun{s: s, profile: profile, runID: runID, result: Result{Status: "success"}}

	owned, err := s.prepareOwnedGames(ctx, profile)
	if err != nil {
		return run.fail(err)
	}
	disabledIDs, err := s.Repo.DisabledProfileGameIDs(profile.ID)
	if err != nil {
		return run.fail(err)
	}
	syncable := syncableGames(owned, disabledIDs)
	run.result.GamesTotal = len(syncable)
	if err := run.syncGames(ctx, syncable); err != nil {
		return run.fail(err)
	}
	run.finalize()
	run.finish()
	return run.result, nil
}

// panicError is a recovered panic. Its text carries the panic value for the log only. Stored and shown, it is the
// generic sentence from steam.UserMessage: a panic is an internal failure, not a Steam answer.
type panicError struct {
	value any
}

func newPanicError(value any) error {
	return &panicError{value: value}
}

func (e *panicError) Error() string {
	return fmt.Sprintf("panic: %v", e.value)
}

// panicStackText formats a recovered panic value and its stack for the log. Secrets are scrubbed by pattern, as for
// other logged text. Paths are kept as-is, like callBound and logSyncPanic; release builds use -trimpath.
func panicStackText(p any) string {
	return steam.RedactSecrets(fmt.Sprintf("%v\n%s", p, debug.Stack()))
}

func (s *Service) prepareOwnedGames(ctx context.Context, profile repository.Profile) ([]steam.OwnedGame, error) {
	owned, err := s.Steam.GetOwnedGames(ctx, profile.SteamID64)
	if err != nil {
		return nil, err
	}
	records := make([]repository.GameRecord, 0, len(owned))
	for _, g := range owned {
		records = append(records, gameRecord(g))
	}
	// One transaction for the whole list and its not-owned sweep: a failure writes nothing, and the run fails.
	if err := s.Repo.SaveOwnedGames(profile.ID, records); err != nil {
		log.Printf("save owned games: %v", redact.Paths(err))
		return nil, err
	}
	return owned, nil
}

func syncableGames(owned []steam.OwnedGame, disabledIDs map[int64]bool) []steam.OwnedGame {
	syncable := make([]steam.OwnedGame, 0, len(owned))
	for _, g := range owned {
		if disabledIDs[g.AppID] {
			continue
		}
		syncable = append(syncable, g)
	}
	return syncable
}

func gameRecord(g steam.OwnedGame) repository.GameRecord {
	return repository.GameRecord{AppID: g.AppID, Name: g.Name, PlaytimeForever: g.PlaytimeForever, Purchased: g.Purchased, Unvetted: g.Unvetted}
}

func (r *fullSyncRun) syncGames(ctx context.Context, games []steam.OwnedGame) error {
	jobs := make(chan steam.OwnedGame)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go r.syncWorker(ctx, jobs, &wg)
	}
	err := dispatchSyncJobs(ctx, jobs, games)
	close(jobs)
	wg.Wait()
	// Updates the throttle skipped are written now, so the row holds the final counters even if FinishSyncRun fails.
	r.flushProgress()
	if err == nil {
		// Cancel can land after every game was handed off: dispatch then has no error, but in-flight games
		// were interrupted and skipped. The run must still end as canceled, not as success.
		err = ctx.Err()
	}
	return err
}

func (r *fullSyncRun) syncWorker(ctx context.Context, jobs <-chan steam.OwnedGame, wg *sync.WaitGroup) {
	defer wg.Done()
	for game := range jobs {
		r.syncJob(ctx, game)
	}
}

// syncJob runs one game and its bookkeeping. The bookkeeping (recordGameFailure, recordGameSuccess) runs on this
// goroutine and calls the repository and OnChange, so a panic there would crash the process unless it is caught
// here. The guard only logs. It does not record a game failure: that bookkeeping may be what panicked.
func (r *fullSyncRun) syncJob(ctx context.Context, game steam.OwnedGame) {
	defer func() {
		if p := recover(); p != nil {
			log.Printf("appid %d: worker panic: %s", game.AppID, panicStackText(p))
		}
	}()
	if err := r.syncGameSafely(ctx, game); err != nil {
		// Interrupted by cancellation, not a game failure: no warning, and the game keeps its stored data.
		// On a failed (canceled) run, games interrupted mid-sync count as neither synced nor failed.
		if ctx.Err() == nil {
			r.recordGameFailure(game, err)
		}
		return
	}
	r.recordGameSuccess()
}

// syncGameSafely runs syncGame for one game. A panic becomes this game's error, so the worker goes on with the next
// game. A worker that died instead would leave dispatchSyncJobs blocked on the unbuffered jobs channel.
func (r *fullSyncRun) syncGameSafely(ctx context.Context, game steam.OwnedGame) (err error) {
	defer func() {
		if p := recover(); p != nil {
			log.Printf("appid %d: sync panic: %s", game.AppID, panicStackText(p))
			err = newPanicError(p)
		}
	}()
	return r.s.syncGame(ctx, r.profile, game)
}

func dispatchSyncJobs(ctx context.Context, jobs chan<- steam.OwnedGame, games []steam.OwnedGame) error {
	for _, game := range games {
		select {
		case jobs <- game:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (r *fullSyncRun) recordGameFailure(game steam.OwnedGame, err error) {
	// The log gets the sentence and the raw cause (usererr.LogText), with paths reduced and secrets scrubbed by pattern
	// (steam.RedactSecrets). The stored warning is saved for display (Sync errors), so it gets only the user-safe
	// sentence (steam.UserMessage), never the logged text.
	log.Print(repository.FormatGameError(game.AppID, steam.RedactSecrets(usererr.LogText(err))))
	if saveErr := r.s.Repo.SaveGameWarning(r.profile.ID, gameRecord(game), steam.UserMessage(err)); saveErr != nil {
		log.Printf("save game warning %d: %v", game.AppID, redact.Paths(saveErr))
	}
	r.mu.Lock()
	r.result.GamesFailed++
	r.mu.Unlock()
	r.updateProgress()
}

func (r *fullSyncRun) recordGameSuccess() {
	r.mu.Lock()
	r.result.GamesSynced++
	r.mu.Unlock()
	r.updateProgress()
}

// progressLocked returns the counters for a progress write. The caller holds r.mu.
func (r *fullSyncRun) progressLocked() (int, int, int) {
	return r.result.GamesTotal, r.result.GamesSynced, r.result.GamesFailed
}

// updateProgress is called after a game's counters changed. It writes them when the throttle allows. Otherwise it
// marks the run dirty for flushProgress. OnChange fires only after a write.
func (r *fullSyncRun) updateProgress() {
	if r.progressWrite(false) {
		r.s.changed()
	}
}

// flushProgress writes the counters once more if an update was skipped and not written since. It runs after the
// workers are done, so nothing else writes concurrently.
func (r *fullSyncRun) flushProgress() {
	if r.progressWrite(true) {
		r.s.changed()
	}
}

// progressWrite decides and writes under progressMu, so writes are ordered and each snapshot is the latest. It reports
// whether it wrote. A game update (flush false) is due when no write has happened yet, when the interval has passed,
// or when throttling is off; otherwise it is skipped and the run is marked dirty. A flush writes only a dirty run.
// A failed write still counts as a write attempt, and its error is logged.
func (r *fullSyncRun) progressWrite(flush bool) bool {
	r.progressMu.Lock()
	defer r.progressMu.Unlock()
	if flush && !r.progressDirty {
		return false
	}
	now := r.s.clock()
	if !flush && !r.progressDue(now) {
		r.progressDirty = true
		return false
	}
	r.progressDirty = false
	r.progressWrote = true
	r.lastProgress = now
	r.mu.Lock()
	total, synced, failed := r.progressLocked()
	r.mu.Unlock()
	if err := r.s.Repo.UpdateSyncRunProgress(r.runID, total, synced, failed); err != nil {
		log.Printf("update sync progress: %v", redact.Paths(err))
	}
	return true
}

// progressDue reports whether a game update may write at now. The caller holds progressMu.
func (r *fullSyncRun) progressDue(now time.Time) bool {
	interval := r.s.progressInterval()
	return !r.progressWrote || interval < 0 || now.Sub(r.lastProgress) >= interval
}

func (r *fullSyncRun) finalize() {
	if r.result.GamesFailed > 0 {
		r.result.Status = "partial"
		errText := fmt.Sprintf("%d of %d games failed to sync", r.result.GamesFailed, r.result.GamesTotal)
		r.result.Error = &errText
	}
	if r.result.GamesSynced > 0 {
		r.touchProfileSynced()
	}
}

func (r *fullSyncRun) touchProfileSynced() {
	if err := r.s.Repo.TouchProfileSynced(r.profile.ID); err != nil {
		log.Printf("touch profile synced: %v", redact.Paths(err))
	}
}

// fail ends the run with err. A user cancel (or app shutdown) ends it as "canceled", not "failed". A deadline or any other
// error ends it as "failed". The stored error is the user-safe sentence (The request was canceled., for a cancel). A run
// that synced at least one game still counts as a sync of the profile.
func (r *fullSyncRun) fail(err error) (Result, error) {
	// The stored run error is exposed in AppState, so it gets the user-safe sentence. The caller logs the raw err.
	errText := steam.UserMessage(err)
	r.result.Status = "failed"
	if errors.Is(err, context.Canceled) {
		r.result.Status = "canceled"
	}
	r.result.Error = &errText
	if r.result.GamesSynced > 0 {
		r.touchProfileSynced()
	}
	r.finish()
	return r.result, err
}

func (r *fullSyncRun) finish() {
	if err := r.s.Repo.FinishSyncRun(r.runID, r.result.Status, r.result.GamesTotal, r.result.GamesSynced, r.result.GamesFailed, r.result.Error); err != nil {
		log.Printf("finish sync run: %v", redact.Paths(err))
	}
	r.s.changed()
}

// syncGame syncs one game for the profile: every eligible achievement set becomes one entry.
// The new IPlayerService API is used first; only non-transient failures fall back to the legacy API.
func (s *Service) syncGame(ctx context.Context, profile repository.Profile, game steam.OwnedGame) error {
	now := time.Now().UTC().Format(time.RFC3339)
	schema, err := s.Steam.GetGameAchievements(ctx, game.AppID)
	if err != nil {
		if !shouldFallbackToLegacy(err) {
			return fmt.Errorf("achievement schema: %w", err)
		}
		// Legacy writes one group-0 entry and prunes every other entry of the game, so it must not run
		// for an app that already has set data. The failure then surfaces and existing entries are kept.
		hasSets, checkErr := s.Repo.HasSetData(game.AppID)
		if checkErr != nil {
			return fmt.Errorf("achievement schema: %w (set data check: %v)", err, checkErr)
		}
		if hasSets {
			return fmt.Errorf("achievement schema: %w", err)
		}
		log.Printf("appid %d: GetGameAchievements failed, using legacy achievement API: %v", game.AppID, redact.Paths(err))
		return s.syncGameLegacy(ctx, profile, game, now)
	}
	if len(schema.Achievements) == 0 {
		return s.saveGameWithoutAchievements(ctx, profile, game, now)
	}
	user, err := s.Steam.GetUserAchievements(ctx, profile.SteamID64, game.AppID)
	if err != nil {
		return fmt.Errorf("user achievements: %w", err)
	}
	entries := buildSetEntries(game.AppID, schema, user)
	// An empty groups answer does not say which DLC is owned: every DLC set would look unowned. The unowned list is
	// then not known, and the stored unowned rows of the app are left as they are.
	return s.saveEntries(ctx, profile, game, entries, len(user.Groups) > 0, now)
}

// syncGameLegacy is the pre-IPlayerService path: one group-0 entry from the old Web API endpoints.
// Remove together with the legacy client methods once Steam documents GetGameAchievements.
func (s *Service) syncGameLegacy(ctx context.Context, profile repository.Profile, game steam.OwnedGame, now string) error {
	schema, err := s.Steam.GetSchemaForGame(ctx, game.AppID)
	if err != nil {
		return fmt.Errorf("achievement schema: %w", err)
	}
	if len(schema) == 0 {
		return s.saveGameWithoutAchievements(ctx, profile, game, now)
	}
	playerAchievements, err := s.Steam.GetPlayerAchievements(ctx, profile.SteamID64, game.AppID)
	if err != nil {
		return fmt.Errorf("player achievements: %w", err)
	}
	globalPercentages, err := s.Steam.GetGlobalAchievementPercentages(ctx, game.AppID)
	if err != nil {
		return fmt.Errorf("global percentages: %w", err)
	}
	stats := buildAchievementStats(schema, playerAchievements, globalPercentages)
	entries := []setEntry{{GroupID: 0, ImageAppID: game.AppID, stats: stats}}
	return s.saveEntries(ctx, profile, game, entries, true, now)
}

// saveGameWithoutAchievements stores the game as no_achievements with its group-0 entry only. An empty schema is
// also what a failed or partial answer from Steam looks like, so when the profile already has achievement data for
// the app it is not taken as "no achievements": nothing is pruned, and the sync fails for this game with
// steam.ErrNoAchievementsReturned (a warning, so the run ends partial). A developer who really removed every
// achievement therefore keeps the warning on every sync.
func (s *Service) saveGameWithoutAchievements(ctx context.Context, profile repository.Profile, game steam.OwnedGame, now string) error {
	stored, err := s.Repo.HasStoredAchievementData(profile.ID, game.AppID)
	if err != nil {
		return err
	}
	if stored {
		return steam.ErrNoAchievementsReturned
	}
	prev, err := s.Repo.ProfileGame(profile.ID, game.AppID, 0)
	if err != nil {
		return err
	}
	update := repository.GameSyncUpdate{
		ProfileID: profile.ID, AppID: game.AppID, Name: game.Name, PlaytimeForever: game.PlaytimeForever,
		HasAchievements: false, AchievementStatus: "no_achievements", SyncedAt: now,
		Sets:             []repository.SetSyncUpdate{{GroupID: 0, WasCompleted: wasEverCompleted(prev), NewlyIncomplete: prev.ManualWasCompleted}},
		UnownedSetsKnown: true,
	}
	if err := s.Repo.SaveGameSync(update); err != nil {
		return err
	}
	s.refreshCovers(ctx, game, []int64{game.AppID})
	return nil
}

// saveEntries writes one successful game sync with the given entries, then refreshes the covers they show.
// Entries may be empty (game has achievements but none is eligible); that prunes all entries of the game.
// A skipped entry is listed as an unowned DLC set (profile_unowned_dlc_sets) instead, for the Discovery list. That
// list is written only when ownershipKnown is true; the stored unowned rows of the app are then replaced by it. The
// skipped sets' covers are refreshed with the written ones, only when they are listed. None of this changes counters,
// tags, snapshots or the new-set rule, because a listed set has no entry.
func (s *Service) saveEntries(ctx context.Context, profile repository.Profile, game steam.OwnedGame, entries []setEntry, ownershipKnown bool, now string) error {
	// Read once, before SaveGameSync writes: a game with no snapshot yet is a first scan, so none of its sets is new.
	// Placeholder rows from SaveGameWarning do not count, and entries pruned earlier do (see HasSyncedEntries).
	known, err := s.Repo.HasSyncedEntries(profile.ID, game.AppID)
	if err != nil {
		return err
	}
	// A new set is flagged only while the game's base set is complete: complete in this sync's entries, or complete at
	// the previous sync when Steam added achievements to the base set in the same update. The stored base row is read
	// only then, and only with a base entry in this sync (none means archived or absent: never complete).
	base, hasBase := baseEntry(entries)
	baseComplete := hasBase && base.stats.completed()
	if known && hasBase && !baseComplete {
		prevBase, err := s.Repo.ProfileGame(profile.ID, game.AppID, 0)
		if err != nil {
			return err
		}
		baseComplete = prevBase.IsCompleted
	}
	sets := make([]repository.SetSyncUpdate, 0, len(entries))
	written := make([]setEntry, 0, len(entries))
	var skipped []setEntry
	for _, entry := range entries {
		prev, err := s.Repo.ProfileGame(profile.ID, game.AppID, entry.GroupID)
		if err != nil {
			return err
		}
		// Without an ownership answer, an empty set of a stored entry does not show that its DLC is unowned: keep the
		// stored flag, so an owned DLC set is not flipped to dlc_not_owned by a transient empty groups answer.
		if !ownershipKnown && prev.Exists {
			entry.DLCNotOwned = prev.DLCNotOwned
		}
		// An unowned DLC set that is not stored yet is not added; it is added on a sync where the DLC is owned.
		if entry.DLCNotOwned && !prev.Exists {
			skipped = append(skipped, entry)
			continue
		}
		// A new set: the game was scanned before, this set has neither a row nor a snapshot (HasHistory keeps a set
		// that was pruned and comes back from being treated as new), and the base set is complete (see baseComplete).
		// A new set added while the base set is incomplete (or absent) is stored without the flag.
		newSet := baseComplete && known && !prev.Exists && !prev.HasHistory
		sets = append(sets, setSyncUpdate(entry, prev, newSet))
		written = append(written, entry)
	}
	update := repository.GameSyncUpdate{
		ProfileID: profile.ID, AppID: game.AppID, Name: game.Name, PlaytimeForever: game.PlaytimeForever,
		HasAchievements: true, AchievementStatus: "ok", Sets: sets, SyncedAt: now,
		UnownedSetsKnown: ownershipKnown,
	}
	shown := written
	if ownershipKnown {
		update.UnownedSets = unownedSetUpdates(skipped)
		shown = slices.Concat(written, skipped)
	}
	if err := s.Repo.SaveGameSync(update); err != nil {
		return err
	}
	s.refreshCovers(ctx, game, coverImageAppIDs(game.AppID, shown))
	return nil
}

// unownedSetUpdates converts the skipped (unowned, not stored) entries into their unowned DLC set rows.
func unownedSetUpdates(skipped []setEntry) []repository.UnownedSetUpdate {
	if len(skipped) == 0 {
		return nil
	}
	out := make([]repository.UnownedSetUpdate, 0, len(skipped))
	for _, entry := range skipped {
		out = append(out, repository.UnownedSetUpdate{
			GroupID: entry.GroupID, Name: entry.Name, DLCAppID: entry.DLCAppID, Order: entry.Order,
			TotalAchievements: entry.stats.total, GlobalAvgPercent: entry.stats.missingAvg,
		})
	}
	return out
}

// setEntry is one eligible achievement set (appid + groupid) of a game for a profile.
type setEntry struct {
	GroupID     int64
	Name        string
	DLCAppID    int64
	ImageAppID  int64 // DLC id when the set is DLC-bound, else the game id
	Order       int
	DLCNotOwned bool // DLC-bound set the profile does not own; shown with the dlc_not_owned tag
	stats       achievementStats
}

// buildSetEntries applies the set eligibility rules to a game schema and a player's unlocks.
// A set is an entry when it is present, public, not developer-only and not archived, and has at least one
// non-archived achievement. DLC ownership does not hide a set here: a DLC-bound set (groupid != 0, dlcappid != 0)
// the player does not own is returned flagged DLCNotOwned. saveEntries then skips such a set unless it is already
// stored for the profile, so an unowned DLC set that is new is not added.
// A DLC group counts as owned when it is present in the user response and not flagged is_achievable:false, or the
// player has any unlocked achievement in it. Achievements whose groupid has no set metadata get a default set (see withDefaultSets).
// Totals count non-archived achievements only. Archived achievements are kept in the entry records.
// The result follows the schema set order; duplicate groupids keep the first set.
func buildSetEntries(appID int64, game steam.GameAchievements, user steam.UserAchievements) []setEntry {
	byGroup := make(map[int64][]steam.SetAchievement)
	for _, a := range game.Achievements {
		byGroup[a.GroupID] = append(byGroup[a.GroupID], a)
	}
	sets := withDefaultSets(game.Sets, byGroup)
	seen := make(map[int64]bool, len(sets))
	entries := make([]setEntry, 0, len(sets))
	for _, set := range sets {
		if seen[set.GroupID] || !setEligible(set) {
			continue
		}
		seen[set.GroupID] = true
		entry, ok := buildSetEntry(appID, set, byGroup[set.GroupID], user)
		if ok {
			entries = append(entries, entry)
		}
	}
	return entries
}

// withDefaultSets appends a default set (public, no DLC, unnamed) for every groupid that has achievements
// but no metadata in sets, including group 0 when sets is empty. Added sets follow in ascending groupid order.
func withDefaultSets(sets []steam.AchievementSet, byGroup map[int64][]steam.SetAchievement) []steam.AchievementSet {
	known := make(map[int64]bool, len(sets))
	for _, set := range sets {
		known[set.GroupID] = true
	}
	var missing []int64
	for groupID := range byGroup {
		if !known[groupID] {
			missing = append(missing, groupID)
		}
	}
	if len(missing) == 0 {
		return sets
	}
	slices.Sort(missing)
	out := make([]steam.AchievementSet, 0, len(sets)+len(missing))
	out = append(out, sets...)
	for _, groupID := range missing {
		out = append(out, steam.AchievementSet{GroupID: groupID, Public: true})
	}
	return out
}

// setEligible reports whether a set is shown at all. DLC ownership is not checked here; see dlcNotOwned.
// Loosening this rule makes sets that already exist in Steam look new: they were ineligible, so they have no row and
// no snapshot, and the next sync flags them as newly added while they are incomplete.
func setEligible(set steam.AchievementSet) bool {
	return !(set.Archived || set.DeveloperOnly || !set.Public)
}

// dlcNotOwned reports a DLC-bound set whose DLC the player does not own: its group is absent from the user response
// or flagged is_achievable:false, and no achievement is unlocked. Steam keeps an unowned DLC's group in the response
// with is_achievable:false, so a bare group entry is not proof of ownership.
func dlcNotOwned(set steam.AchievementSet, achievements []steam.SetAchievement, user steam.UserAchievements) bool {
	notOwnedGroup := !user.Groups[set.GroupID] || user.NotAchievable[set.GroupID]
	return set.GroupID != 0 && set.DLCAppID != 0 && notOwnedGroup && !anyUnlocked(achievements, user)
}

// anyUnlocked reports whether the player has unlocked at least one of the given achievements.
func anyUnlocked(achievements []steam.SetAchievement, user steam.UserAchievements) bool {
	for _, a := range achievements {
		if _, ok := user.Unlocked[a.Key]; ok {
			return true
		}
	}
	return false
}

func buildSetEntry(appID int64, set steam.AchievementSet, achievements []steam.SetAchievement, user steam.UserAchievements) (setEntry, bool) {
	var tally statsTally
	records := make([]repository.AchievementRecord, 0, len(achievements))
	for _, a := range achievements {
		unlockTime, unlocked := user.Unlocked[a.Key]
		records = append(records, repository.AchievementRecord{
			APIName: a.InternalName, GlobalPercent: a.GlobalPercent, Unlocked: unlocked, UnlockTime: unlockTime, Archived: a.Archived,
		})
		if !a.Archived {
			tally.add(unlocked, a.GlobalPercent)
		}
	}
	if tally.total == 0 {
		return setEntry{}, false
	}
	imageAppID := appID
	if set.DLCAppID != 0 {
		imageAppID = set.DLCAppID
	}
	return setEntry{
		GroupID: set.GroupID, Name: set.Name, DLCAppID: set.DLCAppID, ImageAppID: imageAppID, Order: set.Order,
		DLCNotOwned: dlcNotOwned(set, achievements, user),
		stats:       tally.stats(records),
	}, true
}

// setSyncUpdate converts an entry into its repository update. Completion and the was/newly-incomplete flags
// are evaluated against the entry's own previous state. newSet is set by saveEntries for a set that appeared in
// a game already scanned while its base set is complete now or was at the last sync (see newlyIncomplete).
func setSyncUpdate(entry setEntry, prev repository.ProfileGameState, newSet bool) repository.SetSyncUpdate {
	stats := entry.stats
	isCompleted := stats.completed()
	score := stats.score
	return repository.SetSyncUpdate{
		GroupID: entry.GroupID, Name: entry.Name, DLCAppID: entry.DLCAppID, DLCNotOwned: entry.DLCNotOwned, Order: entry.Order,
		TotalAchievements: stats.total, UnlockedAchievements: stats.unlocked, CompletionPercent: stats.completion,
		MissingAvgUnlock: stats.missingAvg, SuggestionScore: &score, IsCompleted: isCompleted,
		WasCompleted: wasEverCompletedNow(prev, isCompleted), NewlyIncomplete: newlyIncomplete(prev, isCompleted, stats.total, newSet),
		Achievements: stats.records,
	}
}

type achievementStats struct {
	records    []repository.AchievementRecord
	total      int
	unlocked   int
	completion float64
	missingAvg *float64
	score      float64
}

// completed reports whether every countable achievement is unlocked. A set with no countable achievement is not complete.
func (s achievementStats) completed() bool {
	return s.total > 0 && s.unlocked == s.total
}

// statsTally counts countable achievements and the missing-average input.
type statsTally struct {
	total        int
	unlocked     int
	missingSum   float64
	missingKnown int
}

func (t *statsTally) add(unlocked bool, globalPercent *float64) {
	t.total++
	if unlocked {
		t.unlocked++
		return
	}
	if globalPercent != nil {
		t.missingSum += *globalPercent
		t.missingKnown++
	}
}

func (t statsTally) stats(records []repository.AchievementRecord) achievementStats {
	s := achievementStats{records: records, total: t.total, unlocked: t.unlocked}
	s.completion = completionPercent(s.unlocked, s.total)
	s.missingAvg = averagePtr(t.missingSum, t.missingKnown)
	s.score = suggestionScore(s.completion, s.missingAvg)
	return s
}

// buildAchievementStats is the legacy-API variant: schema plus player and global data, one group-0 entry.
func buildAchievementStats(schema []steam.SchemaAchievement, playerAchievements []steam.PlayerAchievement, globalPercentages map[string]float64) achievementStats {
	playerMap := playerAchievementMap(playerAchievements)
	var tally statsTally
	records := make([]repository.AchievementRecord, 0, len(schema))
	for _, a := range schema {
		pa := playerMap[a.APIName]
		gp := globalPercentPtr(globalPercentages, a.APIName)
		tally.add(pa.Achieved, gp)
		records = append(records, repository.AchievementRecord{APIName: a.APIName, GlobalPercent: gp, Unlocked: pa.Achieved, UnlockTime: pa.UnlockTime})
	}
	return tally.stats(records)
}

func playerAchievementMap(playerAchievements []steam.PlayerAchievement) map[string]steam.PlayerAchievement {
	playerMap := make(map[string]steam.PlayerAchievement, len(playerAchievements))
	for _, a := range playerAchievements {
		playerMap[a.APIName] = a
	}
	return playerMap
}

func globalPercentPtr(globalPercentages map[string]float64, apiName string) *float64 {
	value, ok := globalPercentages[apiName]
	if !ok {
		return nil
	}
	return &value
}

func completionPercent(unlocked, total int) float64 {
	if total == 0 {
		return 0
	}
	return float64(unlocked) / float64(total) * 100
}

func averagePtr(sum float64, count int) *float64 {
	if count == 0 {
		return nil
	}
	value := sum / float64(count)
	return &value
}

func suggestionScore(completion float64, missingAvg *float64) float64 {
	score := completion * 0.5
	if missingAvg != nil {
		score += *missingAvg * 0.5
	}
	return score
}

func wasEverCompleted(prev repository.ProfileGameState) bool {
	return prev.ManualWasCompleted || prev.WasCompleted || prev.IsCompleted
}

func wasEverCompletedNow(prev repository.ProfileGameState, isCompleted bool) bool {
	return wasEverCompleted(prev) || isCompleted
}

// baseEntry returns the game's base set (groupid 0) entry of these entries; ok is false without one (none eligible,
// or archived).
func baseEntry(entries []setEntry) (setEntry, bool) {
	for _, entry := range entries {
		if entry.GroupID == 0 {
			return entry, true
		}
	}
	return setEntry{}, false
}

// newlyIncomplete reports whether an entry carries the new-achievements flag after this sync. A set that is new
// to a game already scanned is flagged while it is not completed; saveEntries passes newSet only while the base
// set is complete now or was at the last sync. The flag then sticks like the others.
func newlyIncomplete(prev repository.ProfileGameState, isCompleted bool, total int, newSet bool) bool {
	if incompleteAfterManualFlag(prev, isCompleted) {
		return true
	}
	if newSet && !isCompleted {
		return true
	}
	return incompleteAfterNewAchievements(prev, isCompleted, total)
}

func incompleteAfterManualFlag(prev repository.ProfileGameState, isCompleted bool) bool {
	return (prev.NewlyIncomplete || prev.ManualWasCompleted) && !isCompleted
}

func incompleteAfterNewAchievements(prev repository.ProfileGameState, isCompleted bool, total int) bool {
	return prev.Exists && wasCompletedBefore(prev) && !isCompleted && total > prev.TotalAchievements
}

func wasCompletedBefore(prev repository.ProfileGameState) bool {
	return prev.WasCompleted || prev.IsCompleted
}

// shouldFallbackToLegacy reports whether a GetGameAchievements failure should switch to the legacy API.
// Endpoints are undocumented, so a non-transient HTTP status (4xx other than 429, or any other status that is
// not transient) or an EResult error falls back. Transient statuses (429, 500, 502, 503, 504) never fall back.
// The client retries all five (429 honors Retry-After), so one reaching here has used up its attempts and
// surfaces as a normal failure. Transport, context and decode errors surface too.
func shouldFallbackToLegacy(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if _, ok := errors.AsType[*url.Error](err); ok {
		return false
	}
	if statusErr, ok := errors.AsType[*steam.HTTPStatusError](err); ok {
		return !transientSteamStatus(statusErr.Code)
	}
	var eresultErr *steam.EResultError
	return errors.As(err, &eresultErr)
}

func transientSteamStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

// coverImageAppIDs lists the image app ids shown by a game's entries: the game id, then each distinct DLC id.
func coverImageAppIDs(appID int64, entries []setEntry) []int64 {
	ids := []int64{appID}
	for _, entry := range entries {
		if entry.ImageAppID != 0 && !containsAppID(ids, entry.ImageAppID) {
			ids = append(ids, entry.ImageAppID)
		}
	}
	return ids
}

func containsAppID(ids []int64, id int64) bool {
	return slices.Contains(ids, id)
}

// refreshCovers refreshes the cover of every image app id of a game. Failures are logged and never fail the game sync.
func (s *Service) refreshCovers(ctx context.Context, game steam.OwnedGame, imageAppIDs []int64) {
	if s.Images == nil {
		return
	}
	for _, imageAppID := range imageAppIDs {
		if err := s.refreshCover(ctx, game, imageAppID); err != nil {
			log.Printf("refresh cover %d: %v", imageAppID, redact.Paths(err))
		}
	}
}

// refreshCover refreshes one cover, and only when the stored cover is stale (NeedsRefresh), so a fresh
// cover costs no request. A base game first tries the library file Steam lists in GetOwnedGames
// (capsule_filename). The store is asked only when capsule_filename is empty or that file is absent,
// or for DLC ids.
func (s *Service) refreshCover(ctx context.Context, game steam.OwnedGame, imageAppID int64) error {
	prev, err := s.storedCover(imageAppID)
	if err != nil {
		return err
	}
	if !s.Images.NeedsRefresh(imageAppID, prev, time.Now()) {
		return nil
	}
	if imageAppID == game.AppID && game.CapsuleFilename != "" {
		owned := images.ItemAssets{AppID: imageAppID, LibraryCapsule: game.CapsuleFilename}
		res, err := s.Images.RefreshCover(ctx, imageAppID, owned, prev)
		if err != nil {
			return err
		}
		if res.Downloaded {
			return s.saveCover(imageAppID, res)
		}
		// Not found under the owned-games name: ask the store, like a DLC cover.
	}
	assets, err := s.lookupItemAssets(ctx, imageAppID)
	if err != nil {
		return err
	}
	res, err := s.Images.RefreshCover(ctx, imageAppID, assets, prev)
	if err != nil || res.Skipped {
		return err
	}
	return s.saveCover(imageAppID, res)
}

// saveCover stores the cover state of one image app id.
func (s *Service) saveCover(imageAppID int64, res images.Result) error {
	// SaveCover overwrites kind, file, cached and source; RefreshCover returns the kept file's values when
	// it could not download, so the stored cover stays consistent with what is on disk. The file path itself
	// is not stored: Cached only records that a file exists under the game images directory.
	err := s.Repo.SaveCover(repository.CoverUpdate{
		ImageAppID: imageAppID, Kind: res.Kind, FileName: res.FileName, Cached: res.Path != "",
		SourceURL: res.SourceURL, Downloaded: res.Downloaded,
	})
	// A file downloaded in this run under a new name is referenced by no row once the save fails, so it is removed.
	// When the name is unchanged, the file overwrote the stored one that the row still points at, so it is kept.
	// A kept file (Downloaded false) was never written in this run and is never touched.
	if err != nil && res.Downloaded && res.Changed {
		if rmErr := s.Images.RemoveCover(imageAppID, res.FileName); rmErr != nil {
			log.Printf("warn: remove cover %d after failed save: %v", imageAppID, redact.Paths(rmErr))
		}
	}
	return err
}

func (s *Service) storedCover(imageAppID int64) (images.Stored, error) {
	record, ok, err := s.Repo.GetCover(imageAppID)
	if err != nil || !ok {
		return images.Stored{}, err
	}
	stored := images.Stored{Kind: record.Kind, FileName: record.FileName}
	if record.CheckedAt != nil {
		if checked, parseErr := time.Parse(time.RFC3339, *record.CheckedAt); parseErr == nil {
			stored.CheckedAt = checked
		}
	}
	return stored, nil
}

func (s *Service) lookupItemAssets(ctx context.Context, imageAppID int64) (images.ItemAssets, error) {
	items, err := s.Images.StoreItemAssets(ctx, []int64{imageAppID})
	return items[imageAppID], err
}
