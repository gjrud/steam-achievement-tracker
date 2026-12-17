# Testing

This document describes the test strategy, layout, helpers and commands. The [README](../README.md) lists only the basic test commands. Suite coverage and guidance for adding tests are listed here.

In brief: Go tests exercise package APIs against real SQLite databases and a real on-disk image cache, while faking only the Steam and GitHub HTTP endpoints and the OS keyring (go-keyring's in-memory mock). Tests isolate state with temporary directories rather than filesystem mocks. Frontend tests run in jsdom against a mocked Wails binding layer and a mocked runtime; drift checks keep those mocks in step with the Go backend. Mutation testing (gremlins) is a local diagnostic, not a gate.

## Commands

| Goal | Command | Notes |
| --- | --- | --- |
| Frontend tests | `cd frontend && npm test` | `vitest run`, jsdom. No build needed. |
| Backend tests | `go test ./...` | The root package embeds `frontend/dist`; create it first (see below). |
| Race detector | `go test -race ./...` | Some tests fail only under `-race` (see below). |
| Vet | `go vet ./...` | CI runs it on both legs. |
| One package | `go test ./internal/repository -run TestName -v` | Standard `go test` filtering. |
| Benchmark | `go test ./internal/repository -run '^$' -bench BenchmarkDashboard -benchmem` | Diagnostic only. |
| Mutation | `gremlins unleash ./internal/<pkg> -o tmp/gremlins/<pkg>.json` | Run per package. Gremlins is an external tool and is not in `go.mod`. |

## Clean-checkout full verification

Authoritative Linux sequence, matching the CI leg. Requires Go, Node/npm, Linux Wails build dependencies, and the Wails CLI installed at the version in `go.mod` (see [build prerequisites](build-and-release.md#prerequisites)). Run from the repository root:

```sh
set -e
(cd frontend && npm ci)
mkdir -p frontend/dist
touch frontend/dist/.gitkeep
wails3 generate bindings
(cd frontend && npm run build)
(cd frontend && CI=true npm test)
go vet ./...
go test -race ./...
```

Create the placeholder before generating bindings because the root package embeds `all:frontend/dist`. The frontend build replaces the placeholder with built assets.

For Go-only checks, `go test ./internal/...` needs no assets. For repo-wide Go checks, if assets are absent, use only the `mkdir -p frontend/dist` and `touch frontend/dist/.gitkeep` steps above, then run the desired Go command. No npm install/build or bindings generation needed. Windows CI uses this Go-only path; see [CI behavior](build-and-release.md#ci-githubworkflowsciyml).

## Go test layout

No Go test calls `t.Parallel`. Tests that modify process environment (XDG variables, keyring seams, package variables) rely on that. Do not add `t.Parallel` to them.

### Root package (`package main`)

| File | Covers |
| --- | --- |
| `app_test.go` | The Wails-bound `App` methods: `GetAppState` (key and profile presence, the key never returned), init failures, sync single-flight guards and lifecycle, baseline and run tracking, profile save and validation (SteamID, vanity name, player not found, HTTP errors), clear-data combinations of profile data and key, game actions (disable, enable, previously completed, DLC toggle, not-interested toggle), cached image removal, `SaveAPIKey` and `RetryAPIKey`, cancel-and-wait. The clearing gate: `SyncNow` during a clear is refused (`errSyncAlreadyInProgress`), `startSync(false)` during a clear is a no-op, a second clear is rejected while one runs (`TestSecondClearWhileClearingIsRejected`), a clear with no active profile returns `errNoProfile` and releases the gate (`TestClearWithoutActiveProfileReturnsErrorAndReleasesGate`), and a panic reaching the sync goroutine ends the sync with the key scrubbed from the log. |
| `app_callbound_test.go` | `callBound` and `callBoundErr`: a panic is recovered, the panic log has secrets scrubbed (`TestSaveAPIKeyPanicLogScrubsKey`), and the frontend gets only the generic sentence. `TestLogSyncPanicLogsScrubbedAndDoneStillRuns` checks the sync goroutine's panic log and the defer order with `done`. `TestBoundMethodsUseCallBound` parses the root package source: every exported `App` method that returns an error must be one `return callBound(...)` or `callBoundErr(...)` with its own name. |
| `app_errors_test.go` | `userFacingError` (`TestUserFacingError`): exact text per case, raw text only in the log, no forbidden fragments. `TestBoundMethodsUserFacingErrors` checks the lists `boundErrorMethods` (bound methods that return an error), `lifecycleErrorMethods` (Wails service hooks, not bound) and `noErrorAppMethods` (bound methods that return no error) against the exported `App` methods. |
| `app_events_test.go` | The `sync:changed` event sequence: events at start, after each write and at the end, and the final event reporting the idle state. An early exit (no API key) still emits the start and end events, `[true false]` (`TestStartSyncEarlyExitEmitsStartAndEnd`). Also an emitter that is absent. |
| `app_update_test.go` | The update bindings with no updater (one fixed sentence, `GetUpdateState` unavailable), the toggle persisting (and not persisting when unavailable), `GetUpdateState` reading no settings, the toggle loaded when the database opens, and the shutdown bound on a running sync (`syncShutdownWait` shortened) and quiet shutdown. |
| `covers_test.go` | `CoverService` routing: prefix stripping, rejection of non-positive app ids, paths without a leading slash, invalid cover routes, serving of each cover kind, and a race test that reads app paths while `ensureInitialized` runs. |
| `main_test.go` | `focusMainWindow` is nil-safe: a second launch with no main window yet does nothing and does not panic. A visible window is focused only under a running Wails app, which these tests do not start. |
| `service_lifecycle_test.go` | `ServiceStartup` init failure (returns nil, reports the error), `ServiceShutdown` cancels the lifetime context, and `startSync` after shutdown returns `errShuttingDown`. A zero-value `App` has a background context that `ServiceShutdown` does not cancel (`TestAppLiteralContextIsBackground`). |
| `wailslog_test.go` | Forwarding of Wails' `slog` output to the app log, and that Debug is disabled. |
| `window_test.go` | `mainWindowOptions`: frameless from creation on Windows (default decorations kept), hidden and decorated at creation on Linux, and the shared title, size, minimum size and opaque background. |

Helpers in this package: `openTestApp` (isolates directories, registers `logging.Fallback` and service shutdown in cleanup, and runs `ensureInitialized`), `newTestApp` (mocks the keyring, then calls `openTestApp`), `newTestAppWithKey` (same, with a key already stored), `newSteamStub` (an `httptest` server that records requests). Tests also set the `steamBaseURL` field of `App` (tests only) to point sync and validation at the stub.

### internal/appdata

`appdata_test.go`: path layout from `Isolate`, no directory creation by `Resolve`, `0700` creation and tightening by `Ensure`, idempotence, and errors when a path component is a file. `appdatatest` has no tests; it is a helper package.

### internal/config

No tests. It is constants only.

### internal/db

| File | Covers |
| --- | --- |
| `db_test.go` | Fresh schema and defaults, no-op backup skipping, backup of an unversioned database with tables, backup contents match the original. |
| `db_gap_test.go` | Migration failure rolls back to the previous schema, a newer schema is rejected, a failure while recording the version rolls back, a failed migration releases the connection, and file modes of the database and backups. |
| `compact_test.go` | `shouldCompact`: a fresh database (no user tables) is never compacted; compaction runs only when a `compact` migration (2 and 3 in `migrations`) falls in (version, target]. |
| `db_cover_path_test.go` | Migration 2 drops the absolute cover path a version 1 database stored, keeps a cached flag, and compacts the file so the old bytes are gone. |
| `sync_text_migration_test.go` | Migration 3 rewrites raw stored sync text (`profile_games.last_error`, `sync_runs.error`), keeps the app's own sentences and the run summary, maps `context canceled`, leaves NULL and empty values, and is idempotent. |
| `dsn_test.go` | SQLite URI building: escaping, query parameters kept, and a path with special characters opens correctly. |
| `migration4_test.go` | Migration 4 pruning of `game_snapshots` (reader answers unchanged), idempotence and no second backup on reopen, lookup indexes, index use of the lookup queries that live in this package, and the 1M-row startup timing (logged). |
| `migration6_test.go` | Migration 6 adds `profile_game_flags.not_interested` (integer, not null, default 0) on a fresh database; a version 5 database with flag rows upgrades with `not_interested = 0` on existing rows, the other flags kept, and no `profile_games` rows added; re-running the migration SQL fails (the column exists). |
| `migration5_test.go` | Migration 5 creates `profile_unowned_dlc_sets` with its key and both indexes on a fresh database; a version 4 database with rows upgrades with the table empty and no `profile_games` or `game_snapshots` rows added; the migration is idempotent. |
| `schema_inspect_test.go` | Schema inspection errors surface as errors and are not read as an absent table. |

### internal/fsretry

`fsretry_test.go` (all platforms): retry counts, the error returned after the last attempt, non-transient errors returning immediately, success on the first try, and that `Rename`, `Remove` and `RemoveAll` match the `os` results. `transient_windows_test.go` is `//go:build windows`; it runs only on the Windows CI leg. It checks which Win32 codes count as transient.

### internal/images

| File | Covers |
| --- | --- |
| `images_test.go` | Cover refresh chains (library capsule, hero, main, header), fallbacks and mirror hosts, stored-file reuse, stale cover replacement with deletion of old files, fresh-state skipping of the network, content-type rejection, download size limits. Uses `routeTransport` and `statusTransport` (custom `http.RoundTripper`) and `testCache`. |
| `cover_guard_test.go` | Cache constants, client construction (paths and timeout), guards for non-positive app ids (no requests), URL building, content-type and byte-limit boundaries, and removal of other covers. |
| `store_items_test.go` | Steam store asset lookups: batch boundaries, partial results on a batch error, retries of retryable statuses and transport errors up to four attempts in total, no retry for other statuses, cancellation during backoff, and id de-duplication. Uses `storeScriptTransport`. |

### internal/keyring

`keyring_test.go` uses go-keyring's in-memory mock (`zk.MockInit`, `zk.MockInitWithError`). It covers round-trip with trimming, overwrite, invalid input rejected without storing, read-back mismatch (`ErrNotStored`), backend error pass-through, the service and user names, and that no error text contains the key. The `zkSet`, `zkGet` and `zkDelete` package variables are swapped with `t.Cleanup` restores.

### internal/logging

`logging_test.go`: private file and directory modes (POSIX only), stderr fallback after `Fallback`, a race between concurrent `Writer().Write` and `Init`/`Fallback`, and closing of the previous logger on `Init` and `Fallback` (needed for Windows directory removal). Tests call `Fallback` in cleanup before removing a temp log directory.

### internal/redact

`paths_test.go`: `redact.Paths` reduces a path error to its base name (`TestPathsReducesPathErrorsToBaseName`) and leaves other errors unchanged.

### internal/repository

| File | Covers |
| --- | --- |
| `repository_test.go` | Clear-profile scoping and orphaned cover ids, DLC cover precedence, sync warnings and preserved snapshots, tags (computed, cached, cleared when disabled), previously completed flag, suggestion ordering, completed and suggestion splits, set naming, summaries, vetted counts, disabled and not-owned rules, and game-card cover URL cache busting. |
| `repository_gap_test.go` | Stale entry pruning, per-profile summaries, tag scope, card tag order, null suggestion scores, sort table, flag independence, profile updates, sync progress and cancel, and cover saving edge cases. |
| `dashboard_test.go` | Dashboard list contents against card lists, error propagation from both queries, and `BenchmarkDashboard`. |
| `discovery_test.go` | The Discovery list: listed and stored unowned sets both appear (`TestDiscoveryListsBothUnownedSources`), sort order with nulls last and tie-breaks (`TestDiscoverySortOrderNullsLastAndTieBreaks`), disabled and not-owned apps excluded (`TestDiscoveryExcludesDisabledAndNotOwnedApps`), the same disabled rule as the sync's `DisabledProfileGameIDs`, with rows kept for re-enabling (`TestDiscoveryFollowsSyncDisabledRule`), the cover rule (DLC, then game; `TestDiscoveryCoverUsesDLCThenGameCover`), a set never listed twice when a `profile_games` row exists (`TestDiscoveryNeverListsSetTwice`), and the query's index use (`TestDiscoveryCardsQueryUsesIndexes`). Listing writes add no entries or counters (`TestUnownedListingAddsNoEntriesOrCounters`), the listing is replaced only when the answer is known (`TestUnownedRowsReplaceOnlyWhenKnown`), `ClearProfileData` removes listings and their covers, and the owned-games sweep removes listings of apps no longer owned. An unowned stored set's `new_achievements_added` tag and its counter are hidden while unowned (`TestUnownedDLCSetNewFlagHiddenWhileNotOwned`). |
| `profiles_active_test.go` | Active profile selection after deactivate, clear and save. |
| `profiles_clear_test.go` | `ClearProfileData` reads and deletes in one transaction: shared games, achievements, game sets and cover rows that only the cleared profile used are removed; rows another profile still shows are kept; the active profile is read inside the transaction. A timeout guard fails the test if a read goes through the single connection instead of the transaction. |
| `not_interested_test.go` | `ToggleNotInterested` is atomic (`TestToggleNotInterestedIsAtomic`), flips the flag and its tag (`TestToggleNotInterestedFlipsFlagAndTag`), and the tag exists only while the entry is incomplete while the flag and the card's `NotInterested` stay (`TestNotInterestedTagOnlyWhileIncomplete`). A flag on a Discovery-listed set with no entry shows on its `DiscoveryCard` and `ProfileGame` and writes no entry or tag (`TestNotInterestedOnListedDiscoverySet`). A flag set on a Discovery-listed set survives the set becoming an owned stored entry, which then has the tag and sits in the not-interested group (`TestNotInterestedSurvivesListedSetBecomingOwned`). Discovery puts flagged sets after the others, keeping the old order inside each part (`TestDiscoveryPutsNotInterestedLast`). The Not completed groups order candidate, DLC-flagged, not-interested, no-achievements, with both flags in the not-interested group (`TestSuggestionGroupsOrderNotInterested`). |
| `games_lifecycle_test.go` | `ToggleMissingAchievementsInDLC` is atomic: when the tag write fails, the flag is not left toggled (`TestToggleMissingAchievementsInDLCIsAtomic`). `HasStoredAchievementData` is true for this profile's entries (a group other than 0, or an entry with achievements) or the shared `games.has_achievements` flag (`TestHasStoredAchievementData`). `HasSyncedEntries` is true once a snapshot exists for this profile's app, stays true after all entries are pruned, and is false for a placeholder or another profile (`TestHasSyncedEntries`). `ProfileGame` sets `HasHistory` only for an entry with no row but a snapshot (`TestProfileGameHasHistory`). |
| `settings_test.go` | Library settings defaults, per-profile isolation and cleanup. |
| `sets_test.go` | `HasSetData`, and pruning of `game_sets` rows a sync no longer reports (shared rows kept while another profile references them). |
| `id_lists_test.go` | Lists above SQLite's bound-variable limit (JSON-bound id lists), and `int64sJSON` encoding `nil` and empty lists as `[]`. |
| `owned_games_batch_test.go` | `SaveOwnedGames`: same stored state as the per-game path (`UpsertOwnedGame` plus `DisableMissingOwnedGames`), a failing write rolls back the whole batch, an empty list flags every entry not_owned, a 40k list in one transaction (time logged, not asserted), other profiles untouched, and a manual disable survives while a re-own clears only `not_owned`. |
| `snapshots_dedupe_test.go` | `game_snapshots` dedupe: unchanged syncs add no rows, a changed state adds one, completed history survives flips, and the check compares only the latest snapshot. |
| `cleanup_plan_test.go` | The orphan-delete statements that `ClearProfileData` runs use the migration 4 indexes (`SEARCH ... USING [COVERING] INDEX`). |
| `profile_removal_timing_test.go` | Removing one of two profiles with 100k achievement rows each, through `ClearProfileData`; generous 60 s bound, time logged. Skipped under `-short`. |

The benchmark seeds 250 base apps. Every second app has a DLC set and every fifth has an extra set, giving 425 entries. The seed is fixed so runs compare the same rows.

### internal/steam

`client_test.go` drives the Steam client through `httptest` servers (`newTestServer` returns a client and a close function). It covers owned games (private profiles, purchased and vetted lists, the request parameters), achievements (schema, player and global percentages, set parsing from the fixtures in `testdata/`), EResult and HTTP status errors, transient status retries, redaction of the API key and profile identifiers (SteamID64, vanity name) in transport and status errors, malformed JSON, profile resolution, and the retry schedule. The user-achievements `is_achievable` group flag is decoded leniently: `TestGetUserAchievementsNotAchievableGroupFlag` pins that only a clear false (`false`, `"false"`, `0`, `"0"`) lands in `NotAchievable` and that unrecognised values never fail the call, and `TestNotAchievableFlagDecode` is the decoder table. `client_limits_test.go` covers `Retry-After` on 429 (both forms, the 60 s cap, fallback to the backoff, cancellation during the wait), transient body-read retries, the response size caps (including a 10k-game library over 4 MiB), and the byte-cap boundary. Fixtures in `testdata/` are sample Steam responses for PWS2 (game and user achievements, DLC ownership), Portal 2, TF2, and a game without a schema.

`usermessage_test.go` pins `UserMessage`: the sentence per endpoint (`TestUserMessageByEndpoint`), forbidden-text lists (no endpoint, status, body, eresult, URL or key in any sentence), and `TestUserMessageSentencesListsEveryConstant`, which checks that `UserMessageSentences` lists every `userMsg` constant.

Retry tests call `client.SetRetryBackoff(func(int) time.Duration { return 0 })` to avoid real sleeps. The same method with `nil` restores the default delay, and a test checks the default bounds per attempt. Cancellation during backoff is tested with a long delay.

### internal/syncer

| File | Covers |
| --- | --- |
| `syncer_test.go` | Full sync flows against `fakeSteamServer` (built with `newFakeSteamServer`). The fake serves owned games, game and user achievements, and store items. A `redirectTransport` sends Steam URLs to it. Covers partial failure, recovery, cancellation, the API-key redaction in warnings, disabled and no-longer-owned games, concurrency limits, set entries, DLC ownership changes (an unowned DLC set is not added on a first scan, then is added once owned), `buildSetEntries` DLC ownership (`TestBuildSetEntriesDLCOwnedByUnlockedAchievementWithoutGroupFlag`, `TestBuildSetEntriesDLCNotOwnedWithoutUnlocksOrGroupFlag`, `TestBuildSetEntriesDLCNotAchievableGroupIsNotOwned`, `TestBuildSetEntriesDLCNotAchievableWithUnlockIsOwned`, `TestBuildSetEntriesDLCPresentWithoutAchievableFlagIsOwned`), covers (base and DLC, stale and fresh, store fallback, the cover of an unowned DLC set that is listed for Discovery requested once, `TestFullSyncFetchesCoverForUnownedDLCSetListing`), no filesystem path in any table after a cover sync, and the legacy fallback rules. |
| `syncer_changed_test.go` | The `Service` change notification (`changed`) fires at start, progress (throttled by `ProgressInterval`; see [syncer.md](syncer.md#progress-and-change-notifications)) and finish, also when writes fail, and not when the run cannot start. It is nil-safe. |
| `syncer_entries_test.go` | `buildSetEntries` rules: completion boundary, missing average, synthesized sets in group order. |
| `syncer_new_sets_test.go` | New sets on a scanned game: flagged and tagged while incomplete, not flagged when fully unlocked, no entry (and no tag) when archived or empty; the first scan, and the first sync after a `SaveGameWarning` placeholder, flag nothing; a pruned set that returns is not flagged; the flag stays until the set completes (`TestFullSyncNewSet*`, `TestFullSyncFirstScanFlagsNoSet`, `TestFullSyncPrunedSetThatReturnsIsNotFlagged`). A new unowned DLC set gets no entry (no row, `game_sets`, achievements, snapshot or tag) until it is owned, then it is flagged while the base set is complete; while unowned it is listed for Discovery and its cover is requested once (`TestFullSyncNewDLCSetNotOwnedIsSkipped`). A DLC set flagged `is_achievable:false` is listed instead of stored on a first scan, and a stored one is kept, flagged and moved to Discovery until it flips back (`TestFullSyncDLCNotAchievableFirstScanIsListedNotStored`, `TestFullSyncDLCNotAchievableFlipKeepsStoredSet`). The unowned listing rules are pinned by `TestFullSyncUnownedDLCListingRowFields`, `TestFullSyncUnownedDLCSetOwnedLaterIsNewlyIncomplete`, `TestFullSyncEmptyGroupsKeepsUnownedListing`, `TestFullSyncFirstScanWithOnlyUnownedDLC`, `TestFullSyncNoAchievementsPathClearsUnownedListing` and `TestFullSyncLegacyPathClearsUnownedListing`. An empty user-groups answer keeps a stored owned set's flag (`TestFullSyncEmptyGroupsKeepsStoredOwnedDLCSet`), and a DLC set with no countable achievement lists nothing (`TestFullSyncUnownedDLCSetWithoutCountableAchievementsListsNothing`). A first scan stores only the owned DLC sets (`TestFullSyncFirstScanStoresOnlyOwnedSets`). A stored unowned DLC set is kept with its tag (`TestFullSyncStoredUnownedDLCSetIsKept`). A pruned unowned DLC set that returns is skipped (`TestFullSyncPrunedUnownedDLCSetIsSkipped`). Another profile's unowned sync leaves the rows of a profile that owns the DLC intact (`TestFullSyncUnownedDLCSkipKeepsOtherProfileRows`). A second profile's first scan of a game another profile scanned flags nothing (`TestFullSyncSecondProfileFirstScanFlagsNothing`). A set that appears after every entry of the game was pruned is flagged while the base set is complete (`TestFullSyncNewSetAfterAllEntriesPrunedIsFlagged`). Documented limitation: set-then-clear of the manual flag drops the new-set flag and the next sync does not re-flag it (`TestNewSetFlagIsClearedByManualToggleRoundTrip`). A new set of a game whose base set is incomplete, or has no group-0 entry, is stored without the flag or tag (`TestFullSyncNewSetWithIncompleteBaseIsNotFlagged`, `TestFullSyncNewSetWithoutBaseEntryIsNotFlagged`, `TestFullSyncNewSetWithManuallyCompletedBaseIsNotFlagged`, `TestFullSyncOwnedLaterDLCSetWithIncompleteBaseIsNotFlagged`). A base set complete at the last sync and incomplete now flags a new set added in the same update (`TestFullSyncNewSetFlaggedWhenBaseLosesCompletionInSameUpdate`). A base set that was completed earlier but incomplete at the last sync does not flag a new set added later, though `was_completed` is set (`TestFullSyncNewSetNotFlaggedWhenBaseIncompleteAtLastSync`). A base set incomplete at the last sync and complete now flags a new set added in that sync (`TestFullSyncNewSetFlaggedWhenBaseCompletesNow`). `TestNewlyIncompleteNewSetRule` is the pure rule and `TestBaseEntry` the base-set lookup. |
| `syncer_faults_test.go` | Database write failures: the owned-list save (upserts and the not-owned sweep) fails the run and rolls back, with nothing written and no game synced. Warnings, finish, progress, profile touch and cover refresh failures are logged and the sync continues. |
| `syncer_progress_throttle_test.go` | Progress throttle on a fake clock (no sleeps): first write unthrottled, interval gating, trailing flush after a finish failure and after a cancel, a failing progress write logged and not retried per game, and the interval default. The counter snapshot taken after the clock read under `progressMu` is pinned deterministically by `TestProgressSnapshotIsTakenAfterClockRead`. `TestProgressWritesNeverGoBackwards` (four workers, throttling off) is a timing-dependent smoke test and does not pin the ordering alone. |
| `syncer_retry_test.go` | Owned-games failure fails the run and keeps existing data; retryable game status exhaustion gives a partial run; retries that succeed. |

`openTestRepository` opens a real repository under isolated paths. Fixtures (`storeFixture`, `groupFixture`, `achFixture`, `gameFailure`) are built inline.

### internal/update

| File | Covers |
| --- | --- |
| `match_test.go` | `matchAsset` against the real release asset list (portable vs setup, packages, source tarball, `SHA256SUMS`); `TestMatchAssetPortableNames` (the unversioned and the versioned portable name, alone and beside the setup exe, first in list order wins when both are listed, never the setup exe); `appImageTarget` with a fake environment (`fakeEnv`), including an inherited `APPIMAGE` in a process that is not an AppImage run; `hostRefusal` and `installRefusal` (nil verification, wrong digest length); `releasePageURL`. |
| `client_test.go` | The GitHub provider against an `httptest` server (`newStubGitHub`, `providerFor`): AppImage selection, portable selection under both names (unversioned and versioned) with digest verification, missing checksum (notify-only), checksum fetch failure, no release, not newer, no asset for the platform. Also the framework config. The HTTP client has per-phase timeouts but no total timeout (`TestHTTPClientHasNoTotalTimeout`). Redirects must be https with at most 10 requests, i.e. 9 redirects (`TestCheckRedirectPolicy`, and end to end over `httptest`: `TestRedirectToHTTPRefused`, `TestRedirectToHTTPSAllowed`). The wrapper forwards `CloseIdleConnections` to its transport (`TestLimitedTransportForwardsCloseIdleConnections`). The response cap (`maxDownloadBytes`, 512 MiB; `TestHTTPClientHasNoTotalTimeout` asserts the production client uses it; the tests use small limits): exact cap, cap plus one, declared length over the cap refused unread, and the real client over `httptest` (`TestCappedBodyLimit`, `TestDeclaredLengthOverCapRefusedUnread`, `TestLimitedClientOverHTTP`). |
| `phase_test.go` | Phase guards (`canStart`, `cancelable`), the framework event guard, the no-error rule for a framework error event, and the restart refusal sentences. |
| `service_test.go` | The service with a fake environment (`fakeEnv`): unavailable without a stamp (and no log), refusals that never reach the framework, pre-release screening (`TestScreenRelease`), the startup toggle read once, unreadable settings, init-failure logging, cancel and shutdown, and concurrent state, cancel, event and refusal calls. The install tests run the real framework updater (`updater.New` with a test `Host`) against the `httptest` stub (`stagedService`, `installStub`): shutdown during verify removes the staged folder and ends idle (`TestShutdownDuringFinaliseRemovesStagedUpdate`), a cancel during verify ends in ready and keeps it (`TestCancelDuringVerifyEndsReadyKeepsStaged`), the test cleanup removes any folder still staged, a download one byte over the size cap is download-failed (`TestInstallOverSizeCapIsDownloadFailed`), and an exact-cap download stages (`TestInstallAtSizeCapStagesThenShutdownRemoves`) and is removed by shutdown. A release JSON over the cap (the asset under it) fails a manual check with the check sentence and the check-failed log (`TestCheckOverSizeCapJSONIsCheckFailed`), and fails an Install's re-check into available with the check sentence (`TestInstallOverSizeCapJSONIsCheckFailedAndAvailable`). An asset download redirected to plain http is refused by the redirect policy and ends in download-failed, with nothing staged (`TestInstallInsecureAssetRedirectIsDownloadFailed`). They skip on hosts other than linux or windows amd64. |
| `errors_test.go` | `categorize` precedence and that every failure sentence is cause-less. |
| `staging_test.go` | `stagingDirFor`: only `wails-update-*` directories are eligible for removal. |
| `postupdate_test.go` | The startup sweep (`sweepLeftovers`) against `t.TempDir()`: exact names, Windows-only `.old` files, the staging-folder shape and 24-hour age gate (`TestSweepStagingDirShape`, `TestLeftoverMinAgeIsOneDay`), `.bak` rules, a late-added staging entry kept (`TestSweepStagingLateEntryKept`), temp log pattern, the 24-hour age gate on temp logs and restart skip, vanished and foreign temp logs (`removeFile` hook), in-flight staging skip, quiet logging, `RunPostUpdate` no-op when unavailable and one sweep when available. Tests age mtimes with `os.Chtimes` and wait on `Service.postDone`, never sleep; `displayVersion`, `sameFile`, `shouldWriteDisplayVersion`. |
| `postupdate_windows_test.go` | `syncDisplayVersion` against a throwaway HKCU key (`Software\sat-test-<pid>`) that the test creates and deletes. Windows only: it runs on the Windows CI leg. On Linux, `GOOS=windows go test -c ./internal/update` only compiles it. |

Stub GitHub the same way the provider is wired in production: `githubConfig(base, client)` (in `client.go`) with `base` set to an `httptest` server URL and `client` set to an `*http.Client` you control. The provider calls `GET /repos/{owner}/{repo}/releases/latest`, then `SHA256SUMS`, then the asset URL from the release JSON, so the stub's asset `url` values must point at the stub too. Never leave `BaseURL` empty in a test: an empty value means `https://api.github.com`.

### internal/usererr

`usererr_test.go`: the user-facing error type. `Find` returns only errors built by `New` or `Wrap`, the cause reaches the log text only (`LogText`), and `json.Marshal` of an error gives `{}` (`TestErrorMarshalsWithoutFields`), so Wails sends no extra fields to the frontend.

### internal/version

`version_test.go` covers `ParseStamp` (and through it `Valid`: leading zeros, build metadata, a `v` prefix), `IsPrerelease`, and that an unstamped test binary has no version.

## Isolation helpers

### appdatatest (`internal/appdata/appdatatest`)

- `Isolate(t)`: points `XDG_DATA_HOME`, `XDG_CACHE_HOME` and `XDG_STATE_HOME` at subdirectories of `t.TempDir()`, reloads `xdg`, and restores everything at cleanup.
- `Block(t)`: points them at a regular file, so `appdata.Ensure` fails. Returns the path of the blocking file. Used to test the startup-error path.

Never set `HOME` for app paths. Windows does not use it for these paths, and tests should pass on both platforms.

### Keyring mock

Every test that touches the key calls `zk.MockInit()` (go-keyring's in-memory provider) first. `zk.MockInitWithError(err)` makes every call fail. Keyring seams are package variables that tests swap and restore in cleanup.

### Steam stubs

- `httptest.NewServer` plus a handler, for client and app tests (`newSteamStub`, `newTestServer`, and the app events test).
- Custom `http.RoundTripper` types (`routeTransport`, `statusTransport`, `storeScriptTransport`, `redirectTransport`) for image and store tests, where the code builds absolute URLs.
- `fakeSteamServer` for full sync flows (in `syncer_test.go`).
- `steam.Client.SetRetryBackoff` replaces the retry delay, so retry tests run without sleeping.
- `App.steamBaseURL` (tests only) redirects the app's sync and validation clients to a stub.

### Logging

Any test that initializes logging (`logging.Init` through `ensureInitialized`) registers `t.Cleanup(logging.Fallback)` before the temp directory is removed. Cleanups run last-in first-out, so `Fallback` must be registered after the `TempDir` or `Isolate` call.

## Race detector

`go test -race` is part of the CI race check (the Linux and Windows legs both run it). Some regressions appear only under `-race`, and the tests below are written to catch them:

- `TestCoverServiceReadsPathsSafelyWhileInitializing` reads the app paths while `ensureInitialized` writes them. Its comment says that without the race detector the unsynchronized read usually passes silently.
- `TestWriteRacingInitAndFallback` (logging) hammers `Writer` while `Init` and `Fallback` swap the logger. It mainly guards against a deadlock (60 s timeout) and against writes reaching a released file. `-race` adds detection of data races in the logger swap.
- Sync cancellation: the cancellation paths are exercised in `internal/syncer/syncer_test.go` by `TestFullSyncCancellationPersistsFailedRun` and `TestFullSyncCancelAfterAllGamesDispatchedFailsRun`, which cancel with four workers in flight. The App-side sync state is covered by `app_test.go` `TestSyncNowStartsSyncAndRejectsSecondStart` and by `app_events_test.go` `TestSyncEmitsChangedEventsEndingAfterFlagClears`.

## Benchmark

`BenchmarkDashboard` (`internal/repository/dashboard_test.go`) times `Repository.Dashboard` on the synthetic 425-entry dataset. It logs the entry count and reports allocations. It is a local diagnostic. It has no threshold and CI does not run it.

## Mutation testing

`.gremlins.yaml` settings:

- `workers: 2`
- `timeout-coefficient: 20` (the suite takes about 0.3 s per package; the default timeouts give false timeouts under load)
- `exclude-files`: `^frontend/`, `bindings`, `^main\.go$`

Run mutation tests per package because whole-module runs report false timeouts. Write the report to `tmp/gremlins/<pkg>.json` (`tmp/` is git-ignored). A run where more than about 5% of mutants time out should be rerun with a higher coefficient before it is trusted. Gremlins results are not a gate and no coverage threshold exists.

## Frontend tests

Configuration: `vite.config.js` sets `test.environment: 'jsdom'` and `test.setupFiles: ['./src/test/setup.js']`. In test mode, two aliases replace the runtime and the generated bindings (`wails-app-mock.js` and `wails-runtime-mock.js`). See [frontend.md](frontend.md) for the mock APIs.

Suites:

| File | Covers |
| --- | --- |
| `src/App.test.js` | Setup states, API key flows (a failed save puts focus back in the key field), profile validation and save, dashboard views and tag filters, search, card covers, Wails call failures in each action, previously completed flag, card menu mouse behaviour (right click opens it at the pointer, the menu shows no game title, a click elsewhere or Escape closes it, a click inside keeps it, a right click on another card moves it, a refresh keeps it open, a locked menu during an action, a sync-error row's right click ignored during another action, another row's Disable closes the open menu), type-to-search and Escape, search clear button, clear-data confirmation (Cancel, Escape, Enter, a failed clear re-reads the state), library settings. The not-interested flag (`describe('App not interested flag')`): the menu toggles and clears it, a failed toggle shows the error (also in the failure table), the Not completed tag and its chip filter, a completed flagged set shows no tag, chip or toggle, and on Discovery the menu holds only the toggle (no Disable), the toggle flags and clears the card's tags, the tag filter offers only Not interested with counts and combines with search, and with no card flagged the panel shows only the All chip (no Not interested chip), an empty list still shows the panel (`All 0`), and clearing the last flagged card while the Not interested filter is active resets the filter to All. The Discovery view (`describe('App Discovery view')`): the tab order with Discovery third, backend card order and no section header or count, Discovery entries kept out of Not completed, the search over set title, raw set name and base game name, the empty state, a right click on a card opening the toggle-only menu, and a typed letter starting the search. Validate-token tests (a stale or double Validate result is dropped) sit in the setup and API key groups. |
| `src/App.sync.test.js` | Event-driven refresh with fake timers: one read per event, the event gap (`SYNC_EVENT_GAP_MS`) with its leading and trailing read, coalesced bursts, follow-up reads, reads overtaken by actions, the 2 s retry while a sync runs, retry cancellation on success and unmount, unsubscribe on unmount. Sync now: a second click while the call is in flight, no call during a clear, and the already-running refusal (no banner, a quiet refresh, Sync held disabled until the read lands). |
| `src/App.incremental.test.js` | Incremental grid with a controllable `IntersectionObserver` stub (`stubIntersectionObserver`): batch size 48, resets, spacer height and its `aria-hidden`, viewport-sized growth, and a card menu opened on a card added by growth. The observer has no root (the viewport). |
| `src/App.titlebar.test.js` | The title bar on every screen, no tab row in the dashboard body, the document-scroll structure (no inner scroller, the custom scrollbar beside the bar), tab clicks not taking focus, a view change scrolling to the top, Escape and bar presses closing the context menu, the context menu clamped below the bar, and the disabled tabs and gear while the clear-data dialog is open. |
| `src/lib/components/ScrollBar.test.js` | The custom scrollbar (jsdom has no layout, so `scrollHeight`, `clientHeight`, `scrollY` and the track's size are mocked): hidden without overflow, thumb size with the 48 px floor and its position, one update per frame on scroll and resize, `ResizeObserver` growth and its absence, thumb drag math (delta * range / travel), clamping, release and cancel, and track-click paging. |
| `src/lib/format.test.js` | Formatting helpers. |
| `src/lib/sync.test.js` | `syncBand` for every run status and the announce text, `isSyncAlreadyRunningError`, and a drift check that reads `app_errors.go` and matches the `errSyncAlreadyInProgress` declaration against the frontend's sentence. |
| `src/lib/tag.test.js` | Tag derivation, order, tones, labels, and count consistency between `tagCountsFromGames` and the per-tag reference. The chip list is checked against the backend's incomplete tag names, with `dlc_not_owned` left out on purpose: `suggestionTagOptions` offers no chip for it (`offers no chip for dlc_not_owned`), and the pinned chip order no longer lists it. The `not_interested` tag: its label, hover text and neutral tone, its place after Achievements in DLC, hidden on completed sets while still counted on incomplete ones, and `discoveryCardTags` (the three DLC-set tags, plus `not_interested` only on a flagged card). |
| `src/lib/runes-only.test.js` | Compiles every `.svelte` file under `src` in runes mode (`vite.config.js` forces it for the build) and fails on any compiler warning or error, listing file:line. |
| `src/lib/filter.test.js`, `src/lib/game.test.js` | `sortByTitle` (case-insensitive order, the case-only tie as `localeCompare` gives it, input left untouched), `matchesDiscoverySearch` (title, raw set name or base game name; no query matches all) and `cssUrl` (quoting and escaping for the cover's CSS `url()`). |
| `src/lib/components/*.test.js` | `ApiKeyForm` (autofocus on mount, refocus after a failed save, Enter submits, the key-page link), `ClearDataConfirmModal` (toggles, typed confirmation, Enter, Cancel, the copy button and its timer), `DashboardShell` (the search clear button: shown only with text, click clears and refocuses the input; the Discovery view in `describe('DashboardShell Discovery view')`: a bare grid with no heading, intro line or count, each entry rendered through `GameCard` with no base game line, the Set, DLC and Not owned chips in order with tones and tooltips, the 0% bar with `aria-label` `0 / N`, the meta row `0 / N` and playtime, one `Missing avg unlock: X%` line (`a card shows chips Set, DLC, Not owned ...`), no `Global avg` or sets-completed line, the line left out when the rate is unknown (`omits the missing-avg line when the global rate is unknown`), a whole-number rate with no decimal, landscape or placeholder cover, a right click that passes the card to `onOpenGameMenu`, a flagged card's **Not interested** chip after Not owned (only on that card), the empty and no-results states, the Discovery tag filter panel (labelled for Discovery, always shown: with no chip offered only the All chip, and with an empty list `All 0`)), `GameCard` (right click passes its event and the game), `SyncErrorsView` (a right click opens the game menu and cancels the browser menu), `ProfileCard` (fake timers for the 30 s refresh), `SettingsView`, `SummaryStats`, `TitleBar` (DOM, ARIA, `tabindex="-1"` on the window controls, Enter on a tab or the gear, tab and gear clicks, a bar press cancelling focus, window calls, maximise state from the events re-read 120 ms after the last one, listener removal on unmount). |
| `src/lib/update.test.js` | The update store against the mocked update bindings: reads only on `update:changed`, start and stop, a stale or failed read, `later` (in memory, for the version on screen), install and check (rejections, the notice, a second call ignored), the check hold, cancel, restart, `setChecksEnabled` ordering, and the pure helpers. No test calls GitHub. |
| `src/lib/components/UpdateBanner.test.js` | One case per phase (available, notify-only, downloading with a known, unknown or no total, verifying, installing, ready, restarting, the failed download, check and install retries), the checking hold, and the live region (one persistent `role="status"`, no progress announced). |
| `src/lib/components/UpdateSettings.test.js` | Visibility (hidden when unavailable or before the first read), the startup switch (snap-back to the returned value, a rejected change, busy while saving), Check now (`aria-disabled` while locked, focus kept, no run while locked), the status line, the announcer (only while the banner is hidden), and no duplicate error alert. |
| `src/App.update.test.js` | Placement: the banner on the dashboard only (not on the init-error or missing-key screens), the Updates section only when the updater is available, an unavailable updater shows nothing, `update:changed` refreshes without a reload, Install passes the version, Check now and the toggle reach their bindings, and the `update:changed` listener is removed on unmount. |
| `src/test/wails-bindings.test.js` | Drift checks (below). |

`lib/disabled.js` has no direct test file; the dashboard tests exercise it.

Shared helpers (`src/test/app-fixtures.js`; the update tests use `src/test/update-fixtures.js` instead, which has `updateSnapshot`, `latestRelease`, `availableSnapshot`, `fakeUpdateApi`, `loadedStore` and `flush`): state builders (`baseState`, `dashboardState`, `game`, `manyGames`, `syncRun`, `syncingState`, `finishedState`, `missingKeyState`, `profileSetupState`), `emitSyncChanged` (fires `sync:changed` through the runtime mock), `SYNC_EVENT_GAP_MS` (the app's 300 ms event gap, to advance by between two emits), and `settle`/`advance` for fake timers.

Rules when writing frontend tests:

- `setup.js` resets runtime event listeners, the Browser mock and the Window mock after each test. Tests that change backend handlers must call `__resetWailsMocks()` in `afterEach` (the App test files do).
- Under fake timers, use `advance()` and `settle()`. `waitFor` and `userEvent` rely on timers that the fake clock never fires; drive those tests with `fireEvent`. `app-fixtures.js` says the same.

### Title bar manual checks

Vitest covers the bar's DOM, ARIA, `tabindex="-1"` on the window controls, the tab and bar clicks, Enter on a tab, the maximise state from the events, the window calls, the modal's disabled tabs and gear, and the custom scrollbar's math. Jsdom loads no CSS and does no layout or window management, so the items below are manual. Run them on a production build (`wails3 build`, not `wails3 dev`: debug builds always show the native context menu) on KDE Wayland and on Windows 11. Record results with the change.

Go tests (`window_test.go`) cover only the window options per OS. The window itself (`window.go`) is manual, on both OSes, including the Windows frameless creation and, on Linux, the hidden-then-frameless sequence and, on GTK older than 4.16 under Wayland, the empty titlebar set before `Show` (see the GTK check below): also check that the window title shows in the taskbar, task switcher and overview, and note any native-frame flash at startup.

- Frameless window: no native title bar; the window is opaque with no app-drawn corner radius, transparency or shadow; platform default decorations. Windows 11 shows the Wails default frameless decorations.
- Bar on every screen (loading, startup error, missing key, profile setup, dashboard): 42 px high, in the order icon, four tabs, gear, controls on the dashboard; icon and controls only on the other screens; no tab row in the dashboard body.
- Hover and pressed states are visible on tabs, the gear and the controls.
- Maximize state after each of: Windows: Win+Up, Win+Down, snap, the maximize button, drag-restore, startup. KDE: the KWin maximize shortcut, the maximize button, drag-restore, startup. The glyph and the label must match the window.
- Dragging the empty bar, the icon, or the gap between tabs moves the window. Tabs, the gear and the controls do not start a drag.
- Resize from each of the 8 zones starts a resize with the edge under the pointer (KDE Wayland: 5 of 5 tries per zone). A plain click on close fires.
- Maximized: the bar sits at the top of the screen. On Windows, nothing is under the taskbar.
- At 900 px wide: the bar does not wrap, the controls stay fully visible, and tab labels are clipped (ellipsis) rather than overlapping. The free drag area stays usable.
- Escape closes the context menu or the clear-data dialog with focus in the bar.
- A mousedown on the empty bar leaves focus where it was: in the search box, or in the dialog's input. A tab click does not take focus either (the bar cancels it).
- Clear-data dialog open: the backdrop starts below the bar; the window controls and the drag area work; the tabs and the gear are disabled.
- The page scrolls as a document under the fixed bar, which never moves. The incremental grid loads the next batch near the bottom of the page (scroll to the bottom and check the count rises). There is no native scrollbar: nothing is drawn beside the title bar, and the content keeps the full window width.
- Scrollbar versus resize (both OSes): press and drag the thumb, and press the track near its top and bottom ends. No resize starts: the cursor does not turn into a resize cursor over the scrollbar, which sits 6 px in from the right edge (just clear of the 5 px strip), and the track's bottom end sits 15 px above the window's bottom edge (clear of the bottom-right corner square). Also check the track's top end: it starts at y = 56, 14 px below the title bar (level with the top of the dashboard content), so the bar's 5 px top strip does not reach it and nothing is drawn over the bar. Wails' zones are 5 px along each edge and 15 px at the corners; the insets are `--resize-inset-right` and `--resize-inset-bottom` in `style.css`.
- View change resets scroll: scroll down a long list on Not completed, then click Completed (or the gear). The new view opens at the top, not already scrolled.
- Scroll fade: scroll the dashboard so cards pass under the bar. They fade out over about 20 px below the bar instead of stopping at a hard edge. At the top of the page the heading is not dimmed. The tabs, gear and controls stay clickable, and the scrollbar thumb is not faded (the fade stops 20 px short of the right edge).
- Bottom fade and outline: scroll the dashboard so cards pass the bottom of the window. They fade out over about 20 px above the bottom edge. At the end of the page the last row is not dimmed. The scrollbar thumb is not faded, and the context menu and the clear-data dialog are drawn over the fade. A 1 px line (the colour of the title bar's bottom line) runs around the whole window, including over the title bar, the close button and the modal backdrop. It does not block clicks, window drags or edge resizing. The outline stays when the window is maximized; check it on both OSes next to the compositor's own border or shadow, for a doubled edge.
- Bar alignment: the icon, the four tab labels, the gear glyph and the minimize, maximize and close glyphs share one horizontal centre line (y = 21 px). Look for a label or glyph that sits higher or lower than its neighbours, and for blurry (half-pixel) 1 px lines in the control glyphs. The gear and the controls are the same width, and the divider sits between the gear and Minimize.
- Margins and card width: on the dashboard the content is 28 px from the window's left and right edges (above the 720 px breakpoint) and 14 px below the title bar, the cards are 218 px wide at a 1210 px window, and the tag "New achievements added" stays on one line (24 px tall). The loading, startup error, setup and Settings screens are centred in the window. The scrollbar takes no layout space.
- Scrollbar look: the custom scrollbar is the same width at rest, on hover and while dragging, so nothing shifts under the pointer. A faint groove runs the track's full height; the thumb is a rounded steel-blue bar, lighter on hover and accent blue while dragged. There are no arrow buttons and no corner square. On a very long list (thousands of games) the thumb is at least 48 px long and can be grabbed. The thumb is hidden on Settings and on any view short enough to fit. Check on WebView2 (Windows 11) and WebKitGTK (KDE Wayland). If the platform draws its own scrollbar next to ours, record it.
- Scrollbar smoothness (WebKitGTK especially): on Not completed, switch to Completed and back, then drag the thumb a long way. The drag and the wheel stay smooth; the page follows the pointer 1:1 (the thumb does not lag or stall). This is why the page scrolls as a document and not in an inner box.
- Scrollbar interaction: a click on the track above or below the thumb pages one track height (the window height less the title bar, the content gap and the bottom inset), so no content is skipped under the bar. The wheel over the scrollbar scrolls the page. The thumb follows the page when it grows (scroll to the bottom of a long list and let the next batch load). With the clear-data dialog open, the backdrop covers the scrollbar and it cannot be dragged.
- Scrollbar drag release: press and drag the thumb, release the mouse button outside the window, then move the pointer back in. The thumb must no longer follow the pointer.
- The track's end is clear of the bottom-right corner: dragging the window's bottom-right corner still resizes it, and a press on the last pixels of the track does not start a resize.
- Title bar icon: the bar shows the app icon (not a placeholder glyph). A press on the icon drags the window, except on the ring's top-left arc, which touches the 15x15 top-left resize corner zone (a press there starts a resize).
- Clear-data dialog in a short window (about 600 px high): the dialog's `max-height` is 100% of the backdrop's grid row, so its content scrolls and the confirm and cancel buttons stay reachable on WebKitGTK and WebView2.
- Text input focus (search box, API key, profile, clear-data confirm): one crisp 2 px accent ring (`#66c0f4`: a single 2 px outline with `outline-offset: -1px`, so it sits 1 px inside and 1 px outside the border box, centred on the border edge) that follows the 12 px radius, with no grey band outside it, no second native ring, and no change in the box size. It is one stroke, not a stacked border and shadow, so the corners should not ripple. CSS cascades are not tested in jsdom, so check this by eye on WebKitGTK and WebView2, at 100%, 125% and 150% display scaling (on Windows a 2 px outline can round unevenly at fractional scaling: look for a soft or uneven outer edge). Not yet checked on WebView2.
- The context menu opens near the bar and stays inside the window. Right-click on the bar shows no native menu in a production build.
- GTK older than 4.16 under Wayland (the AppImage's bundled GTK 4.14; the Ubuntu 24.04 deb, with system GTK), with `forceClientDecorations` (`window_csd_gtk4.go`), on KDE (KWin) and GNOME (Mutter): no compositor title bar; the title shows in the taskbar, task switcher and overview; square, opaque corners and no shadow halo; resize from all edges and corners; drag on the app title bar; maximize, restore and tile. Repeat on GTK 4.16 or later.

### Drift checks (`wails-bindings.test.js`)

These checks keep the hand-written mock aligned with the Go backend:

1. Every mock export has a generated binding with the same argument count. The mock must spell out its parameters (no rest parameters).
2. Every generated binding has a mock export.
3. Every name `App.svelte` imports from the bindings exists in the generated file.
4. `syncChangedEvent` is the same string in `app.go` and `App.svelte`.

The generated-bindings tests need `frontend/bindings`, which is git-ignored. With `CI` set to `1` or `true` (GitHub Actions sets it), a missing file fails the suite. Locally, the bindings tests are skipped when the file is absent. Generate it with `wails3 generate bindings` from the repository root. The event-name check reads only sources and always runs.

After changing an exported `App` method: regenerate the bindings, then update `frontend/src/test/wails-app-mock.js` (explicit parameters, same order, no rest arguments).

## CI behavior

CI behavior is defined in `.github/workflows/ci.yml` (see [build-and-release.md](build-and-release.md)).

- Linux leg: Node 22 and `npm ci`, Wails CLI, placeholder `frontend/dist`, `wails3 generate bindings`, `npm run build`, `npm test` (so the drift checks run with bindings present), `go vet ./...`, `go test -race ./...`.
- Windows leg: placeholder `frontend/dist`, `CGO_ENABLED=1`, `go vet ./...`, `go test -race ./...`, and a production build smoke test. It does not run frontend tests and does not generate bindings. The root package still compiles because of the placeholder.

## Manual update checks

Some updater behavior depends on a real host, a real release, or timing, so no automated test covers it: the Cancel and busy-rule behavior in the UI, a failed Restart that can be retried, the staged folder removed on close, the not-writable folder, a hanging download, the Windows swap and relaunch, and the AppImage swap and rollback checks. The list is in [updater.md](updater.md#manual-checks). The local updater-test recipe (stamp an old `VERSION`, run the build) is in [updater.md](updater.md#local-test-build). Do not commit any temporary change made for a manual check, such as a short `HelperReadyTimeout`.

## Installer manual checks

- Windows uninstall with leftover update folders (needs an installed copy and the NSIS installer; not run in CI). Each case starts from a fresh install. A payload folder is `$INSTDIR\wails-update-123` holding `.artifact` and `steam-achievement-tracker-windows-amd64-portable.exe`.
  - Case 1: a payload folder plus an empty `$INSTDIR\wails-update-789`. Uninstall and expect both folders and the install folder gone, and the data, cache and API key kept.
  - Case 2: a payload folder, a second payload folder `wails-update-456` that also holds an unrelated `notes.txt`, and a plain file named `wails-update-x`. Uninstall and expect `wails-update-123` gone, `wails-update-456` kept with only `notes.txt` in it, `wails-update-x` kept, so the install folder stays; data, cache and API key kept.

## Adding tests

Go:

- Use `appdatatest.Isolate(t)` for any test that uses the repository, the cover cache, or logs. Call `t.Cleanup(logging.Fallback)` after isolation if `Init` runs.
- For keyring use, call `zk.MockInit()` first. Swap seams only through the helpers in the test file, and do not call `t.Parallel`.
- For Steam, use `newTestServer` or `newSteamStub` and call `SetRetryBackoff` to skip sleeps. Never let a test reach the real Steam API. For GitHub, see [internal/update](#internalupdate).
- For repository behavior, use `testRepositoryPath` (in the `internal/repository` tests) or `openTestRepository` (in the `internal/syncer` tests) so the database is real and temporary.
- Keep the key out of expected error text. Existing tests check that a key never appears in an error (`TestSaveAPIKeyErrorsNeverContainTheKey`, `TestTransportErrorDoesNotLeakAPIKey`); follow that pattern for any new error path that touches the key.
- Put cross-platform file mode checks behind `runtime.GOOS != "windows"`.
- New exported `App` method that returns an error: its body is a single `return callBound(...)` or `callBoundErr(...)` with the method's own name (`TestBoundMethodsUseCallBound` reads the source). List it in `boundErrorMethods` and add a row to the `calls` table in `TestBoundMethodsUserFacingErrors` (`app_errors_test.go`). A Wails lifecycle hook that returns an error (`ServiceStartup`, `ServiceShutdown`) is not bound: list it in `lifecycleErrorMethods` instead. A method that returns no error goes in `noErrorAppMethods`, a deliberate exception (Wails binds every exported method).
- New Steam user sentence: add a `userMsg` constant in `internal/steam/usermessage.go` and list it in `UserMessageSentences` (`TestUserMessageSentencesListsEveryConstant` fails otherwise). `TestSyncTextSafeSentencesCoverAppSentences` then fails until the sentence is in `syncTextSafeSentences` (`internal/db/db.go`). Append it to that list: no database older than version 3 can hold a new sentence, so appending is safe. Never remove or edit an entry, because migration 3 still runs on older databases; rewriting text that is already stored needs a new migration.

Frontend:

- Add pure logic to `src/lib/*.js` with a matching `*.test.js`. Test components with `@testing-library/svelte`.
- For a new backend call, add the export to `wails-app-mock.js` with explicit parameters, add a handler default that rejects, and add a case in `App.test.js` or a component test.
- For a new `sync:changed` behavior, use `emitSyncChanged()` and the fake-timer helpers.
- For grid changes, use the `INITIAL`/`STEP` exports and the `IntersectionObserver` stub in `App.incremental.test.js`.

Before opening a pull request, run `npm test` in `frontend/`, plus `go vet ./...` and `go test -race ./...` with `dist` present.
