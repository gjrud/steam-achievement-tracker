package repository

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
)

type Repository struct {
	db *sql.DB
}

const almostThereThreshold = 40

func New(db *sql.DB) *Repository { return &Repository{db: db} }

type Profile struct {
	ID           int64   `json:"id"`
	SteamID64    string  `json:"steamId64"`
	DisplayName  string  `json:"displayName"`
	AvatarURL    *string `json:"avatarUrl"`
	CreatedAt    string  `json:"createdAt"`
	UpdatedAt    string  `json:"updatedAt"`
	LastSyncedAt *string `json:"lastSyncedAt"`
}

type Summary struct {
	CompletedSetsCount          int     `json:"completedSetsCount"`
	CompletedGamesCount         int     `json:"completedGamesCount"`
	CompletedSetsVettedCount    int     `json:"completedSetsVettedCount"`
	CompletedGamesVettedCount   int     `json:"completedGamesVettedCount"`
	PurchasedGamesCount         int     `json:"purchasedGamesCount"`
	TotalUnlockedCount          int     `json:"totalUnlockedCount"`
	OwnedGamesCount             int     `json:"ownedGamesCount"`
	GamesWithAchievementsCount  int     `json:"gamesWithAchievementsCount"`
	TotalAchievementsUnlocked   int     `json:"totalAchievementsUnlocked"`
	TotalAchievementsAvailable  int     `json:"totalAchievementsAvailable"`
	NewlyIncompleteGamesCount   int     `json:"newlyIncompleteGamesCount"`
	OverallCompletionPercentage float64 `json:"overallCompletionPercentage"`
}

type SyncRun struct {
	ID          int64   `json:"id"`
	ProfileID   *int64  `json:"profileId"`
	StartedAt   string  `json:"startedAt"`
	FinishedAt  *string `json:"finishedAt"`
	Status      string  `json:"status"`
	GamesTotal  int     `json:"gamesTotal"`
	GamesSynced int     `json:"gamesSynced"`
	GamesFailed int     `json:"gamesFailed"`
	Error       *string `json:"error"`
}

// GameCard is one dashboard entry: a game (group 0) or one achievement set of a game (groupid != 0).
type GameCard struct {
	AppID                int64    `json:"appid"`
	GroupID              int64    `json:"groupId"`
	EntryKey             string   `json:"entryKey"`
	Name                 string   `json:"name"`
	SetName              string   `json:"setName"`
	IsSet                bool     `json:"isSet"`
	DLCAppID             int64    `json:"dlcAppId"`
	CoverKind            string   `json:"coverKind"`
	PlaytimeForever      int      `json:"playtimeForever"`
	CoverURL             string   `json:"coverUrl"`
	HasAchievements      bool     `json:"hasAchievements"`
	AchievementStatus    string   `json:"achievementStatus"`
	TotalAchievements    int      `json:"totalAchievements"`
	UnlockedAchievements int      `json:"unlockedAchievements"`
	CompletionPercent    float64  `json:"completionPercent"`
	MissingAvgUnlock     *float64 `json:"missingAvgUnlock"`
	SuggestionScore      *float64 `json:"suggestionScore"`
	IsCompleted          bool     `json:"isCompleted"`
	WasCompleted         bool     `json:"wasCompleted"`
	NewlyIncomplete      bool     `json:"newlyIncomplete"`
	SyncWarning          bool     `json:"syncWarning"`
	LastError            *string  `json:"lastError"`
	LastErrorAt          *string  `json:"lastErrorAt"`
	LastSyncedAt         *string  `json:"lastSyncedAt"`
	ManualWasCompleted   bool     `json:"manualWasCompleted"`
	MissingDLC           bool     `json:"missingAchievementsInDLC"`
	// NotInterested is the manual not-interested flag. It is true whenever the flag is set, completed cards included.
	NotInterested bool `json:"notInterested"`
	DLCNotOwned   bool `json:"dlcNotOwned"`
	// Unvetted is true when the entry's app (base game, set or DLC set of it) is not in the profile's vetted list.
	Unvetted       bool     `json:"unvetted"`
	ManualDisabled bool     `json:"manuallyDisabled"`
	Disabled       bool     `json:"disabled"`
	DisabledReason *string  `json:"disabledReason"`
	Tags           []string `json:"tags"`
}

// DiscoveryCard is one unowned DLC achievement set of the Discovery list: a DLC-bound set the profile does not own,
// whether it is stored (dlc_not_owned entry) or only listed (profile_unowned_dlc_sets). Its Name is the set title
// (DisplayName of the game and set name), SetName is the raw set name and GameName the base game's name.
// CompletedSets counts the app's completed owned entries (base and DLC sets, disabled ones included). GlobalAvgPercent
// is the average global unlock percent of the set's locked counted achievements (all of them for an unowned set), nil
// when unknown.
type DiscoveryCard struct {
	AppID             int64    `json:"appid"`
	GroupID           int64    `json:"groupId"`
	EntryKey          string   `json:"entryKey"`
	Name              string   `json:"name"`
	SetName           string   `json:"setName"`
	GameName          string   `json:"gameName"`
	DLCAppID          int64    `json:"dlcAppId"`
	CoverKind         string   `json:"coverKind"`
	CoverURL          string   `json:"coverUrl"`
	PlaytimeForever   int      `json:"playtimeForever"`
	TotalAchievements int      `json:"totalAchievements"`
	GlobalAvgPercent  *float64 `json:"globalAvgPercent"`
	CompletedSets     int      `json:"completedSets"`
	// NotInterested is the manual not-interested flag of the set's entry (the flag row may have no profile_games entry).
	NotInterested bool `json:"notInterested"`
}

type Dashboard struct {
	Summary       Summary         `json:"summary"`
	LatestSyncRun *SyncRun        `json:"latestSyncRun"`
	Suggestions   []GameCard      `json:"suggestions"`
	Completed     []GameCard      `json:"completed"`
	Warnings      []GameCard      `json:"warnings"`
	Disabled      []GameCard      `json:"disabled"`
	Discovery     []DiscoveryCard `json:"discovery"`
}

type GameRecord struct {
	AppID           int64
	Name            string
	PlaytimeForever int
	Purchased       bool
	// Unvetted mirrors steam.OwnedGame.Unvetted: true for an unvetted app seen in the library. Stored as
	// profile_owned_games.vetted=0; the zero value means vetted.
	Unvetted bool
}

type AchievementRecord struct {
	APIName       string
	GlobalPercent *float64
	Unlocked      bool
	UnlockTime    *int64
	Archived      bool
}

type ProfileGameState struct {
	Exists               bool
	TotalAchievements    int
	UnlockedAchievements int
	CompletionPercent    float64
	MissingAvgUnlock     *float64
	SuggestionScore      *float64
	IsCompleted          bool
	WasCompleted         bool
	NewlyIncomplete      bool
	SyncWarning          bool
	LastSyncedAt         *string
	ManualWasCompleted   bool
	MissingDLC           bool
	NotInterested        bool
	Disabled             bool
	// DLCNotOwned is the stored dlc_not_owned flag of an existing entry (false when there is no row).
	DLCNotOwned bool
	// HasHistory is true when a game_snapshots row exists for the entry, i.e. the set was seen before for this
	// profile even though it has no profile_games row now. Filled only when the entry has no profile_games row
	// (profileGameHistory); an existing row leaves it false.
	HasHistory bool
}

// GameSyncUpdate is one game sync. Sets holds every eligible entry (achievement set) of the game for the profile.
// An empty Sets prunes all profile entries of the game.
//
// UnownedSets lists the DLC-bound sets the profile does not own that are not stored as entries. When UnownedSetsKnown
// is true it is the complete list for the app, and the app's stored unowned rows are replaced by it. When false (Steam
// gave no ownership answer, so no set can be told apart), the stored unowned rows are kept, except the rows of sets
// written in this update, which are removed because the profile now has them as entries.
type GameSyncUpdate struct {
	ProfileID         int64
	AppID             int64
	Name              string
	PlaytimeForever   int
	HasAchievements   bool
	AchievementStatus string
	Sets              []SetSyncUpdate
	UnownedSets       []UnownedSetUpdate
	UnownedSetsKnown  bool
	SyncedAt          string
}

// UnownedSetUpdate is one DLC-bound set the profile does not own and that is not stored as an entry. DLCAppID is the
// DLC id (the cover image app id of the set). GlobalAvgPercent is the average global unlock percent of its counted
// achievements with a known percent, nil when none is known.
type UnownedSetUpdate struct {
	GroupID           int64
	Name              string
	DLCAppID          int64
	Order             int
	TotalAchievements int
	GlobalAvgPercent  *float64
}

// SetSyncUpdate is one entry (appid + groupid) of a GameSyncUpdate.
// Achievements of the set are stored with groupid = GroupID; Archived marks achievements excluded from counts.
type SetSyncUpdate struct {
	GroupID              int64
	Name                 string // set name from Steam ("" for base set)
	DLCAppID             int64  // 0 unless the set is bound to a DLC
	DLCNotOwned          bool   // DLC-bound set whose DLC the profile does not own (group absent or is_achievable:false, no unlock)
	Order                int
	TotalAchievements    int
	UnlockedAchievements int
	CompletionPercent    float64
	MissingAvgUnlock     *float64
	SuggestionScore      *float64
	IsCompleted          bool
	WasCompleted         bool
	NewlyIncomplete      bool
	SyncWarning          bool
	LastError            *string
	Achievements         []AchievementRecord
}

// CoverUpdate describes the cover cached for an image app id (appid, or DLC id for DLC-bound sets).
// Kind is "library", "hero", "header" or "main". Cached false means no cover file is available; the file itself
// lives under paths.GameImages and is never recorded in the database.
type CoverUpdate struct {
	ImageAppID int64
	Kind       string
	FileName   string
	Cached     bool
	SourceURL  string
	Downloaded bool // true sets downloaded_at to now; false keeps the previous value
}

type CoverRecord struct {
	ImageAppID   int64
	Kind         string
	FileName     string
	Cached       bool
	SourceURL    string
	CheckedAt    *string
	DownloadedAt *string
}

// entryRef identifies one profile entry (appid + groupid).
type entryRef struct {
	AppID   int64
	GroupID int64
}

// effectiveCoverAppIDSQL selects the app id whose cached cover is displayed for an entry. A DLC-bound entry
// shows its DLC's cover when that cover is cached, otherwise it falls back to the parent game's cover.
// Non-DLC entries always use the game id. Requires aliases pg (profile_games) and gs (game_sets).
const effectiveCoverAppIDSQL = `(case when coalesce(gs.dlcappid,0)<>0 and exists (
		select 1 from cover_images own where own.image_appid=gs.dlcappid and own.cached=1
	) then gs.dlcappid else pg.appid end)`

func (r *Repository) Close() error { return r.db.Close() }

func scanProfile(row *sql.Row) (*Profile, error) {
	var p Profile
	var avatar, last sql.NullString
	err := row.Scan(&p.ID, &p.SteamID64, &p.DisplayName, &avatar, &p.CreatedAt, &p.UpdatedAt, &last)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p.AvatarURL = stringPtr(avatar)
	p.LastSyncedAt = stringPtr(last)
	return &p, nil
}

func scanSyncRun(row *sql.Row) (*SyncRun, error) {
	var r SyncRun
	var pid sql.NullInt64
	var finished, errText sql.NullString
	err := row.Scan(&r.ID, &pid, &r.StartedAt, &finished, &r.Status, &r.GamesTotal, &r.GamesSynced, &r.GamesFailed, &errText)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if pid.Valid {
		v := pid.Int64
		r.ProfileID = &v
	}
	r.FinishedAt = stringPtr(finished)
	r.Error = stringPtr(errText)
	return &r, nil
}

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}
func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// int64sJSON encodes ids as a JSON array for `... in (select value from json_each(?))`. One bound array keeps a
// statement under SQLite's bound-variable limit (32766) however long the list is.
// An empty or nil slice encodes as "[]": json.Marshal(nil) gives "null", and json_each('null') yields one NULL row,
// which makes `not in` match nothing.
func int64sJSON(ids []int64) (string, error) {
	if len(ids) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(ids)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func floatPtr(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	x := v.Float64
	return &x
}
func nullFloat(v sql.NullFloat64) float64 {
	if !v.Valid {
		return 0
	}
	return v.Float64
}
func stringPtr(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	x := v.String
	return &x
}

// FormatGameError is the log line for a failed game, from the text of usererr.LogText. It is for the log only: the warning stored
// and shown for the game is the user-facing sentence (steam.UserMessage). Do not store it.
func FormatGameError(appID int64, logText string) string {
	return fmt.Sprintf("appid %d: %s", appID, logText)
}

// EntryKey is the stable frontend key of an entry: "<appid>:<groupid>".
func EntryKey(appID, groupID int64) string {
	return fmt.Sprintf("%d:%d", appID, groupID)
}

// DisplayName is the entry title. Group 0 is the game name. A set name that already contains the
// game name is used as is; otherwise "<game> – <set>". Unnamed sets become "<game> – Set <groupid>".
func DisplayName(gameName, setName string, groupID int64) string {
	if groupID == 0 {
		return gameName
	}
	setName = strings.TrimSpace(setName)
	if setName == "" {
		return fmt.Sprintf("%s – Set %d", gameName, groupID)
	}
	if gameName != "" && strings.Contains(strings.ToLower(setName), strings.ToLower(gameName)) {
		return setName
	}
	if gameName == "" {
		return setName
	}
	return gameName + " – " + setName
}

// coverURL builds the served cover URL for an image app. Empty when no cached file exists.
func coverURL(imageAppID int64, fileName string, cached bool, downloadedAt sql.NullString) string {
	if !cached || fileName == "" || imageAppID <= 0 {
		return ""
	}
	url := fmt.Sprintf("/game-covers/%d/%s", imageAppID, fileName)
	if downloadedAt.Valid && downloadedAt.String != "" {
		url += "?v=" + downloadedAt.String
	}
	return url
}
