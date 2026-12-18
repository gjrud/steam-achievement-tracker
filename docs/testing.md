# Testing

This document describes the test strategy, layout, helpers and commands. The [README](../README.md) lists only the basic test commands. CI behavior is in [build-and-release.md](build-and-release.md#ci-githubworkflowsciyml).

Go tests exercise package APIs against real SQLite databases and a real on-disk image cache. They fake only the Steam and GitHub HTTP endpoints and the OS keyring (go-keyring's in-memory mock), and isolate state with temporary directories rather than filesystem mocks. Frontend tests run in jsdom against a mocked Wails binding layer and a mocked runtime; drift checks keep those mocks in step with the Go backend. Mutation testing (gremlins) is a local diagnostic, not a gate.

## Commands

| Goal | Command | Notes |
| --- | --- | --- |
| Frontend tests | `cd frontend && npm test` | `vitest run`, jsdom. No build needed. |
| Backend tests | `go test ./...` | The root package embeds `frontend/dist`; create it first (see below). |
| Race detector | `go test -race ./...` | Some tests fail only under `-race` (see below). |
| Vet | `go vet ./...` | CI runs it on both legs. |
| One package | `go test ./internal/repository -run TestName -v` | Standard `go test` filtering. |
| Benchmark | `go test ./internal/repository -run '^$' -bench BenchmarkDashboard -benchmem` | Diagnostic only: no threshold, not run in CI. Times `Repository.Dashboard` on a fixed synthetic 425-entry dataset. |
| Mutation | `gremlins unleash ./internal/<pkg> -o tmp/gremlins/<pkg>.json` | Run per package. Gremlins is an external tool and is not in `go.mod`. See [Mutation testing](#mutation-testing). |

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

For Go-only checks, `go test ./internal/...` needs no assets. For repo-wide Go checks, if assets are absent, use only the `mkdir -p frontend/dist` and `touch frontend/dist/.gitkeep` steps above, then run the desired Go command. The Windows CI leg uses this placeholder path with `go test -race ./...`.

## Go test layout

No Go test calls `t.Parallel`. Tests that modify process environment (XDG variables, keyring seams, package variables) rely on that. Do not add `t.Parallel` to them.

Test names state what they pin, so these tables give the scope of each file, not a list of cases. Names appear only where a test guards something that is not obvious.

### Root package (`package main`)

| File | Covers |
| --- | --- |
| `app_test.go` | The Wails-bound `App` methods: state (the key is never returned), init failures, sync single-flight guards and lifecycle, profile save and validation, clear-data combinations of profile data and key, game actions, `SaveAPIKey` and `RetryAPIKey`, cancel-and-wait. Also the clearing gate: a sync is refused or a no-op while a clear runs, a second clear is rejected, and a clear with no profile releases the gate. A panic reaching the sync goroutine ends the sync with the key scrubbed from the log. |
| `app_callbound_test.go` | `callBound` and `callBoundErr`: a panic is recovered, logged with secrets scrubbed, and the frontend gets only the generic sentence. `TestBoundMethodsUseCallBound` parses the root package source: every exported `App` method that returns an error must be one `return callBound(...)` or `callBoundErr(...)` with its own name. |
| `app_errors_test.go` | `userFacingError`: exact text per case, raw text only in the log. `TestBoundMethodsUserFacingErrors` checks `boundErrorMethods`, `lifecycleErrorMethods` and `noErrorAppMethods` against the exported `App` methods. |
| `app_events_test.go` | The `sync:changed` event sequence (start, each write, end; the final event reports idle), including an early exit with no API key and an absent emitter. |
| `app_update_test.go` | The update bindings with and without an updater, the toggle persisting, and shutdown bounded on a running sync. |
| `covers_test.go` | `CoverService` routing and cover kinds, plus a race test that reads app paths while `ensureInitialized` runs. |
| `main_test.go` | `focusMainWindow` is nil-safe before a main window exists. |
| `service_lifecycle_test.go` | `ServiceStartup` init failure, `ServiceShutdown` cancelling the lifetime context, `startSync` after shutdown returning `errShuttingDown`. |
| `wailslog_test.go` | Forwarding of Wails' `slog` output to the app log; Debug disabled. |
| `window_test.go` | `mainWindowOptions` per OS. The window itself is a [manual check](#title-bar-manual-checks). |

Helpers: `openTestApp` (isolates directories, registers `logging.Fallback` and service shutdown in cleanup, runs `ensureInitialized`), `newTestApp` (mocks the keyring, then `openTestApp`), `newTestAppWithKey` (same, with a key stored), `newSteamStub` (an `httptest` server that records requests). Tests set the `steamBaseURL` field of `App` (tests only) to point sync and validation at the stub.

### Small packages

- `internal/appdata`: path layout from `Isolate`, no directory creation by `Resolve`, `0700` creation and tightening by `Ensure`, errors when a path component is a file. `appdatatest` is a helper package with no tests.
- `internal/fsretry`: retry counts, non-transient errors returning immediately, and `Rename`, `Remove` and `RemoveAll` matching `os`. `transient_windows_test.go` (Windows CI leg only) checks which Win32 codes count as transient.
- `internal/keyring`: round-trip with trimming, overwrite, invalid input rejected, read-back mismatch (`ErrNotStored`), backend errors passed through, and that no error text contains the key. Uses go-keyring's in-memory mock (see below).
- `internal/logging`: private file and directory modes (POSIX only), stderr fallback after `Fallback`, a race between concurrent `Writer().Write` and `Init`/`Fallback`, and closing of the previous logger on `Init` and `Fallback` (needed for Windows directory removal).
- `internal/redact`, `internal/usererr`, `internal/version`: one test file each for path redaction, the user-facing error type (`Find`, `LogText`, empty JSON marshal), and version stamp parsing.
- `internal/config` is constants only and has no tests.

### internal/db

| File | Covers |
| --- | --- |
| `db_test.go`, `db_gap_test.go` | Fresh schema and defaults, backup rules, migration failure rolling back, newer schemas rejected, connection release on failure, file modes. |
| `compact_test.go` | `shouldCompact`: a fresh database is never compacted; compaction runs only when a `compact` migration falls in (version, target]. |
| `migration4_test.go`, `migration5_test.go`, `migration6_test.go` | Per-migration upgrade from the previous version: new tables, columns and indexes, existing rows kept, no extra rows added (migration 4 instead prunes `game_snapshots`), and idempotence for 4 and 5 (migration 6 is not repeatable: re-running its SQL fails because the column exists, `TestMigration6IsNotRepeatable`). Migration 4 also covers `game_snapshots` pruning and the 1M-row startup timing (logged). |
| `db_cover_path_test.go`, `sync_text_migration_test.go` | Migrations 2 and 3: the old absolute cover path is dropped and the file compacted; raw stored sync text is rewritten while the app's own sentences are kept. |
| `dsn_test.go`, `schema_inspect_test.go` | SQLite URI building with special characters; schema inspection errors surface as errors. |

### internal/images

| File | Covers |
| --- | --- |
| `images_test.go` | Cover refresh chains, fallbacks and mirror hosts, stored-file reuse, stale replacement, fresh-state skipping of the network, content-type rejection, size limits. Uses `routeTransport`, `statusTransport` (custom `http.RoundTripper`) and `testCache`. |
| `cover_guard_test.go` | Non-positive app ids make no requests, URL building, content-type and byte-limit boundaries, removal of other covers. |
| `cover_download_policy_test.go` | Redirect policy (https only, allowed hosts only, loops stop and are not retried), temp-file safety in `writeCover` (no reuse of a leftover name, concurrent writes, cleanup on a copy error), and truncation of logged error bodies. |
| `store_items_test.go` | Steam store asset lookups: batch boundaries, partial results, retries (up to four attempts), cancellation during backoff, id de-duplication. Uses `storeScriptTransport`. |

### internal/repository

All tests use a real temporary database (`testRepositoryPath`).

| File | Covers |
| --- | --- |
| `repository_test.go`, `repository_gap_test.go` | Clear-profile scoping and orphaned covers, tags and their order, flags, suggestion ordering and groups, completed and suggestion splits, summaries, pruning, per-profile summaries, sort table, sync progress and cancel, cover URL cache busting. |
| `covers_lookup_test.go` | Which entries display a cover app id (`EntriesForImageApp`), orphan cover-row deletion that keeps displayed covers, and index use of the lookups. |
| `dashboard_test.go` | Dashboard lists against card lists, error propagation, and `BenchmarkDashboard`. |
| `discovery_test.go` | The Discovery list: which unowned sets appear (listed and stored, never twice), exclusion of disabled and not-owned apps, sort order (nulls last), cover precedence, index use, listing writes adding no entries or counters, replacement only when the answer is known, and cleanup on clear and on owned-games sweeps. |
| `not_interested_test.go` | `ToggleNotInterested` atomicity and its tag, the tag only on incomplete entries, a flag on a Discovery-listed set surviving the set becoming owned, Discovery and Not-completed group ordering with the flag. |
| `games_lifecycle_test.go` | `ToggleMissingAchievementsInDLC` atomicity, and `HasStoredAchievementData`, `HasSyncedEntries`, `ProfileGame.HasHistory` rules. |
| `profiles_active_test.go`, `profiles_clear_test.go` | Active profile selection; `ClearProfileData` reads and deletes in one transaction (a timeout guard fails the test if a read bypasses it), keeping rows another profile still shows. |
| `settings_test.go`, `sets_test.go`, `id_lists_test.go` | Library settings per profile, `game_sets` pruning, JSON-bound id lists above SQLite's bound-variable limit. |
| `owned_games_batch_test.go`, `snapshots_dedupe_test.go` | `SaveOwnedGames` equals the per-game path, rolls back as a batch, and handles a 40k list; `game_snapshots` dedupe compares only the latest snapshot. |
| `cleanup_plan_test.go`, `profile_removal_timing_test.go` | The orphan-delete statements use the migration 4 indexes; removing a profile with 100k achievement rows under a generous 60 s bound (skipped under `-short`). |

### internal/steam

`client_test.go` drives the Steam client through `httptest` servers (`newTestServer`): owned games, achievements and set parsing from `testdata/` fixtures, EResult and HTTP status errors, retries, redaction of the API key and profile identifiers, malformed JSON, profile resolution. The `is_achievable` group flag is decoded leniently (only a clear false counts; unrecognised values never fail the call). `client_limits_test.go` covers `Retry-After` on 429, transient body-read retries, and the response size caps. `usermessage_test.go` pins `UserMessage` sentences per endpoint and that `UserMessageSentences` lists every `userMsg` constant.

See also [steam-client.md](steam-client.md#tests-and-base-url-stubbing).

### internal/syncer

The per-file table is in [syncer.md](syncer.md#tests). Tests run full syncs against `fakeSteamServer` (built with `newFakeSteamServer`; a `redirectTransport` sends Steam URLs to it). Progress throttling runs on a fake clock, with no sleeps. `TestProgressWritesNeverGoBackwards` is a timing-dependent smoke test; `TestProgressSnapshotIsTakenAfterClockRead` pins the ordering. `openTestRepository` opens a real repository under isolated paths. Fixtures (`storeFixture`, `groupFixture`, `achFixture`, `gameFailure`) are built inline.

### internal/update

| File | Covers |
| --- | --- |
| `match_test.go` | `matchAsset` against the real release asset list (portable vs setup, packages, `SHA256SUMS`), `appImageTarget` with a fake environment (`fakeEnv`), `hostRefusal`, `installRefusal`, `releasePageURL`. |
| `client_test.go` | The GitHub provider against an `httptest` server (`newStubGitHub`, `providerFor`): asset selection, digest verification, missing checksum (notify-only), no release, not newer. The HTTP client has per-phase timeouts but no total timeout, redirects must be https with at most 10 requests, and the response size cap is enforced (exact cap, cap plus one, declared length over the cap refused unread). |
| `phase_test.go`, `errors_test.go`, `staging_test.go` | Phase guards, framework event guard, failure categorization with cause-less sentences, and that only `wails-update-*` directories are eligible for removal. |
| `service_test.go` | The service with a fake environment: unavailable without a stamp, refusals that never reach the framework, pre-release screening, settings and shutdown. The install tests run the real framework updater (`updater.New` with a test `Host`) against the `httptest` stub (`stagedService`, `installStub`): shutdown or cancel during verify, size caps on download and on release JSON, and an asset redirect to plain http refused. They skip on hosts other than linux or windows amd64. |
| `postupdate_test.go` | The startup sweep (`sweepLeftovers`) against `t.TempDir()`: exact names, `.old` and `.bak` rules, staging-folder shape and 24-hour age gate, temp log pattern and age gate. Tests age mtimes with `os.Chtimes` and wait on `Service.postDone`, never sleep. |
| `postupdate_windows_test.go` | `syncDisplayVersion` against a throwaway HKCU key that the test creates and deletes. Windows CI leg only. On Linux, `GOOS=windows go test -c ./internal/update` only compiles it. |

Stub GitHub the same way the provider is wired in production: `githubConfig(base, client)` (in `client.go`) with `base` set to an `httptest` server URL and `client` set to an `*http.Client` you control. The provider calls `GET /repos/{owner}/{repo}/releases/latest`, then `SHA256SUMS`, then the asset URL from the release JSON, so the stub's asset `url` values must point at the stub too. Never leave `BaseURL` empty in a test: an empty value means `https://api.github.com`.

## Isolation helpers

### appdatatest and the keyring mock

`appdatatest.Isolate(t)` points the XDG data, cache and state directories at `t.TempDir()`; `Block(t)` points them at a regular file so `appdata.Ensure` fails. Never set `HOME` for app paths: Windows does not use it. The helper, the keyring seams and the mock backend (`zk.MockInit` before any test that touches the key) are described in [platform.md](platform.md#appdatatest-tests-only) and [platform.md](platform.md#test-seams-and-mock-backend).

### Steam stubs

- `httptest.NewServer` plus a handler, for client and app tests (`newSteamStub`, `newTestServer`).
- Custom `http.RoundTripper` types (`routeTransport`, `statusTransport`, `storeScriptTransport`, `redirectTransport`) for image and store tests, where the code builds absolute URLs.
- `fakeSteamServer` for full sync flows (in `syncer_test.go`).
- `steam.Client.SetRetryBackoff` replaces the retry delay, so retry tests run without sleeping.
- `App.steamBaseURL` (tests only) redirects the app's sync and validation clients to a stub.

### Logging

Any test that initializes logging (`logging.Init` through `ensureInitialized`) registers `t.Cleanup(logging.Fallback)` before the temp directory is removed. Cleanups run last-in first-out, so `Fallback` must be registered after the `TempDir` or `Isolate` call.

## Race detector

`go test -race` runs on both CI legs. Some regressions appear only under `-race`:

- `TestCoverServiceReadsPathsSafelyWhileInitializing` reads the app paths while `ensureInitialized` writes them. Without the race detector the unsynchronized read usually passes silently.
- `TestWriteRacingInitAndFallback` (logging) hammers `Writer` while `Init` and `Fallback` swap the logger. It mainly guards against a deadlock (60 s timeout) and against writes reaching a released file. `-race` adds detection of data races in the logger swap.
- Sync cancellation: `TestFullSyncCancellationPersistsCanceledRun` and `TestFullSyncCancelAfterAllGamesDispatchedEndsCanceled` (`internal/syncer/syncer_test.go`) cancel with four workers in flight. The App-side sync state is covered by `TestSyncNowStartsSyncAndRejectsSecondStart` (`app_test.go`) and `TestSyncEmitsChangedEventsEndingAfterFlagClears` (`app_events_test.go`).

## Mutation testing

`.gremlins.yaml` sets `workers: 2`, `timeout-coefficient: 20` (the suite takes about 0.3 s per package; the default timeouts give false timeouts under load) and excludes `^frontend/`, `bindings` and `^main\.go$`.

Run per package, because whole-module runs report false timeouts. Write the report to `tmp/gremlins/<pkg>.json` (`tmp/` is git-ignored). Rerun with a higher coefficient before trusting a run where more than about 5% of mutants time out. Results are not a gate and no coverage threshold exists.

## Frontend tests

Configuration: `vite.config.js` sets `test.environment: 'jsdom'` and `test.setupFiles: ['./src/test/setup.js']`. In test mode, two aliases replace the runtime and the generated bindings (`wails-app-mock.js` and `wails-runtime-mock.js`). The mocks, fixtures and helpers (`app-fixtures.js`, `update-fixtures.js`, `setup.js`) are described in [frontend.md](frontend.md#test-setup-frontendsrctest).

Suites:

| File | Covers |
| --- | --- |
| `src/App.test.js` | The main flows: setup states, API key and profile flows, dashboard views and tag filters, search and type-to-search, covers, Wails call failures in each action, game actions and the card context menu, clear-data confirmation, library settings. Separate `describe` blocks cover the not-interested flag and the Discovery view. |
| `src/App.sync.test.js` | Event-driven refresh with fake timers: one read per event, the event gap (`SYNC_EVENT_GAP_MS`), coalesced bursts, reads overtaken by actions, retry while a sync runs, unsubscribe on unmount, and Sync now guards. |
| `src/App.incremental.test.js` | Incremental grid with a controllable `IntersectionObserver` stub (`stubIntersectionObserver`): batch size, resets, spacer, viewport-sized growth. |
| `src/App.titlebar.test.js` | The title bar on every screen, document-scroll structure, tab clicks not taking focus, view change scrolling to the top, context menu clamping and closing, and the disabled tabs and gear while the clear-data dialog is open. |
| `src/App.update.test.js` | Placement of the update banner and settings section, `update:changed` refresh, and that Install, Check now and the toggle reach their bindings. |
| `src/lib/components/*.test.js` | One file per component (`ApiKeyForm`, `ClearDataConfirmModal`, `DashboardShell`, `GameCard`, `SyncErrorsView`, `ProfileCard`, `SettingsView`, `SummaryStats`, `TitleBar`, `ScrollBar`, `UpdateBanner`, `UpdateSettings`). `ScrollBar` mocks `scrollHeight`, `clientHeight`, `scrollY` and the track size because jsdom has no layout. |
| `src/lib/*.test.js` | Pure logic: formatting, sync bands, tags and tag counts, search, sort and `cssUrl` helpers, the update store, and `runes-only.test.js`, which compiles every `.svelte` file in runes mode and fails on any compiler warning. `sync.test.js` reads `app_errors.go` to check the already-running sentence. `tag.test.js` pins the incomplete tag names and chip order by hand (kept in sync with `internal/repository/tags.go`; a renamed Go tag fails nothing), and leaves `dlc_not_owned` out of the chips on purpose. |
| `src/test/wails-bindings.test.js` | Drift checks (below). |

`lib/disabled.js` has no direct test file; the dashboard tests exercise it.

Rules when writing frontend tests:

- `setup.js` resets runtime event listeners, the Browser mock and the Window mock after each test. Tests that change backend handlers must call `__resetWailsMocks()` in `afterEach` (the App test files do).
- Under fake timers, use `advance()` and `settle()`. `waitFor` and `userEvent` rely on timers that the fake clock never fires; drive those tests with `fireEvent`.

### Drift checks (`wails-bindings.test.js`)

These checks keep the hand-written mock aligned with the Go backend:

1. Every mock export has a generated binding with the same argument count. The mock must spell out its parameters (no rest parameters).
2. Every generated binding has a mock export.
3. Every name `App.svelte` imports from the bindings exists in the generated file.
4. `syncChangedEvent` is the same string in `app.go` and `App.svelte`.

The generated-bindings tests need `frontend/bindings`, which is git-ignored. With `CI` set to `1` or `true` (GitHub Actions sets it), a missing file fails the suite. Locally, the bindings tests are skipped when the file is absent. Generate it with `wails3 generate bindings` from the repository root. The event-name check reads only sources and always runs. The check compares argument counts only, so keep the parameter order the same by hand. The steps for changing an exported method are in [app-service.md](app-service.md#frontend-binding-contract).

## Title bar manual checks

Vitest covers the bar's DOM, ARIA, clicks, the maximise state from events, window calls, the modal's disabled tabs and gear, and the custom scrollbar's math. Jsdom loads no CSS and does no layout or window management, so the items below are manual. The window itself (`window.go`) is manual too: Go tests (`window_test.go`) cover only the window options per OS.

Run them on a production build (`wails3 build`, not `wails3 dev`: debug builds always show the native context menu) on KDE Wayland and on Windows 11. Record results with the change. The geometry (sizes, insets, fades, resize zones) is described in [frontend.md](frontend.md#title-bar-and-scroll-layout); check that the screen matches it.

**Window and bar**

- Frameless window: no native title bar, opaque, no app-drawn corner radius, transparency or shadow; platform default decorations. The title shows in the taskbar, task switcher and overview. Note any native-frame flash at startup, including the Windows frameless creation and the Linux hidden-then-frameless sequence.
- The bar appears on every screen (loading, startup error, missing key, profile setup, dashboard) with the right items: icon, tabs, gear and controls on the dashboard; icon and controls only on the others. Hover and pressed states are visible. The app icon shows (not a placeholder), and everything shares one centre line with no blurry half-pixel lines.
- Maximize state after each of: Windows: Win+Up, Win+Down, snap, the maximize button, drag-restore, startup. KDE: the KWin maximize shortcut, the maximize button, drag-restore, startup. The glyph and the label must match the window. Maximized, the bar sits at the top of the screen (on Windows, nothing is under the taskbar).
- Dragging the empty bar, the icon, or the gap between tabs moves the window. Tabs, the gear and the controls do not start a drag. Resize from each of the 8 zones starts a resize with the edge under the pointer (KDE Wayland: 5 of 5 tries per zone). A plain click on close fires. A press on the icon's top-left arc starts a resize, not a drag.
- At 900 px wide: the bar does not wrap, the controls stay fully visible, tab labels are clipped (ellipsis) rather than overlapping, and the drag area stays usable.
- Escape closes the context menu or the clear-data dialog with focus in the bar. A mousedown on the empty bar leaves focus where it was (search box or dialog input), and a tab click does not take focus.
- The context menu opens near the bar and stays inside the window. Right-click on the bar shows no native menu in a production build.
- Clear-data dialog: the backdrop starts below the bar, the window controls and drag area work, and the tabs and gear are disabled. In a short window (about 600 px high) the dialog's content scrolls and the confirm and cancel buttons stay reachable on WebKitGTK and WebView2.

**Scrolling, scrollbar and edges**

- The page scrolls as a document under the fixed bar. There is no native scrollbar, nothing is drawn beside the bar, and content keeps the full width. A view change opens at the top. The incremental grid loads the next batch near the bottom (scroll down and check the count rises).
- Scrollbar versus resize (both OSes): press and drag the thumb, and press the track near both ends. No resize starts and the cursor does not turn into a resize cursor over the scrollbar. The track clears the bottom-right corner (dragging the corner still resizes) and nothing is drawn over the title bar. If Wails' resize zones change, see [upgrading Wails](build-and-release.md#upgrading-wails).
- Scrollbar behavior: same width at rest, on hover and while dragging; no arrow buttons or corner square; a thumb at least 48 px long on a very long list; hidden when the view fits. Dragging and the wheel stay smooth, with the page following the pointer 1:1 (WebKitGTK especially; this is why the page scrolls as a document). To check: on Not completed, switch to Completed and back, then drag the thumb a long way. A click on the track pages by one track height with no content skipped under the bar. The wheel over the scrollbar scrolls the page. The thumb follows the page as it grows. With the clear-data dialog open, the scrollbar cannot be dragged. Press and drag the thumb, release outside the window, move the pointer back in: the thumb no longer follows. If the platform draws its own scrollbar next to ours, record it.
- Fades and outline: cards fade under the bar and at the bottom edge instead of stopping at a hard edge; at the top and end of a page the content is not dimmed; the scrollbar thumb, tabs and controls are not faded or blocked; the context menu and clear-data dialog draw over the bottom fade. A 1 px outline runs around the whole window (over the bar, close button and modal backdrop) without blocking clicks, drags or edge resizing. It stays when maximized; check both OSes next to the compositor's own border or shadow for a doubled edge.
- Margins and card width: the dashboard margins and card width match [frontend.md](frontend.md#title-bar-and-scroll-layout), the tag "New achievements added" stays on one line, and the loading, startup error, setup and Settings screens are centred. The scrollbar takes no layout space.

**Focus ring**

- Text inputs (search box, API key, profile, clear-data confirm) show one crisp 2 px accent ring (`#66c0f4`, a single outline with `outline-offset: -1px`, centred on the border edge) that follows the 12 px radius, with no grey band outside it, no second native ring and no change in box size. CSS cascades are not tested in jsdom, so check this by eye on WebKitGTK and WebView2 at 100%, 125% and 150% display scaling (on Windows a 2 px outline can round unevenly at fractional scaling). Not yet checked on WebView2.

**GTK older than 4.16 under Wayland** (the AppImage's bundled GTK 4.14; the Ubuntu 24.04 deb, with system GTK), with `forceClientDecorations` (`window_csd_gtk4.go`), on KDE (KWin) and GNOME (Mutter): no compositor title bar; the title shows in the taskbar, task switcher and overview; square, opaque corners and no shadow halo; resize from all edges and corners; drag on the app title bar; maximize, restore and tile. Repeat on GTK 4.16 or later.

## Other manual checks

- **Updater:** behavior that depends on a real host, release or timing is listed in [updater.md](updater.md#manual-checks), with the local test-build recipe in [updater.md](updater.md#local-test-build). Do not commit a temporary change made for a manual check, such as a short `HelperReadyTimeout`.
- **Windows uninstall with leftover update folders:** see [platform.md](platform.md#uninstall-manual-check). Not run in CI.

## Adding tests

Go:

- Use `appdatatest.Isolate(t)` for any test that uses the repository, the cover cache, or logs (see [Logging](#logging) for the cleanup order), call `zk.MockInit()` first for keyring use, and do not call `t.Parallel`.
- For Steam, use `newTestServer` or `newSteamStub` and call `SetRetryBackoff` to skip sleeps. Never let a test reach the real Steam API. For GitHub, see [internal/update](#internalupdate).
- For repository behavior, use `testRepositoryPath` (in the `internal/repository` tests) or `openTestRepository` (in the `internal/syncer` tests) so the database is real and temporary.
- Keep the key out of expected error text. Existing tests check that a key never appears in an error (`TestSaveAPIKeyErrorsNeverContainTheKey`, `TestTransportErrorDoesNotLeakAPIKey`); follow that pattern for any new error path that touches the key.
- Put cross-platform file mode checks behind `runtime.GOOS != "windows"`.
- New exported `App` method that returns an error: its body is a single `return callBound(...)` or `callBoundErr(...)` with the method's own name (`TestBoundMethodsUseCallBound` reads the source). List it in `boundErrorMethods` and add a row to the `calls` table in `TestBoundMethodsUserFacingErrors` (`app_errors_test.go`). A Wails lifecycle hook that returns an error (`ServiceStartup`, `ServiceShutdown`) is not bound: list it in `lifecycleErrorMethods` instead. A method that returns no error goes in `noErrorAppMethods`, a deliberate exception (Wails binds every exported method).
- New Steam user sentence: add a `userMsg` constant in `internal/steam/usermessage.go` and list it in `UserMessageSentences` (`TestUserMessageSentencesListsEveryConstant` fails otherwise). `TestSyncTextSafeSentencesCoverAppSentences` then fails until the sentence is in `syncTextSafeSentences` (`internal/db/db.go`). Append it to that list: no database older than version 3 can hold a new sentence, so appending is safe. Never remove or edit an entry, because migration 3 still runs on older databases; rewriting text that is already stored needs a new migration.

Frontend:

- Add pure logic to `src/lib/*.js` with a matching `*.test.js`. Test components with `@testing-library/svelte`.
- For a new backend call, regenerate the bindings and update `wails-app-mock.js` (explicit parameters in the same order, a handler default that rejects), then add a case in `App.test.js` or a component test.
- For a new `sync:changed` behavior, use `emitSyncChanged()` and the fake-timer helpers.
- For grid changes, use the `INITIAL`/`STEP` exports and the `IntersectionObserver` stub in `App.incremental.test.js`.

Before opening a pull request, run `npm test` in `frontend/`, plus `go vet ./...` and `go test -race ./...` with `dist` present.
