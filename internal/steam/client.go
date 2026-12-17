package steam

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gjrud/steam-achievement-tracker/internal/usererr"
)

const defaultBaseURL = "https://api.steampowered.com"

type Client struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client

	// SkipUnvettedApps sends skip_unvetted_apps=true, hiding unvetted (new) apps from GetOwnedGames.
	// The zero value (false) requests them, which is the default library behavior.
	SkipUnvettedApps bool
	// ExcludePlayedFreeGames asks GetOwnedGames for purchased games only (include_played_free_games=false)
	// and skips the second purchased-list request. The zero value (false) includes played free games.
	ExcludePlayedFreeGames bool

	retryBackoff func(attempt int) time.Duration
	// retrySleep waits d before a retry, or returns ctx.Err() when ctx is done first. nil uses a timer.
	// Tests replace it to check Retry-After waits without sleeping.
	retrySleep func(ctx context.Context, d time.Duration) error
}

type PlayerSummary struct {
	SteamID64   string `json:"steamId64"`
	DisplayName string `json:"displayName"`
	AvatarURL   string `json:"avatarUrl"`
}

type OwnedGame struct {
	AppID           int64
	Name            string
	PlaytimeForever int
	// CapsuleFilename is the library capsule file name Steam lists for the game (trimmed). It is
	// relative to steam/apps/<appid>/ and may be empty.
	CapsuleFilename string
	// Purchased is true when the game is in the account's purchased list. Games present only because they
	// were played for free are false. With Client.ExcludePlayedFreeGames set, the library is the purchased
	// list, so every game is true.
	Purchased bool
	// Unvetted is true when the app is not in Steam's vetted list. Unvetted (new) apps are returned only when
	// Client.SkipUnvettedApps is unset; with it set, the library already excludes them, so no game is Unvetted
	// and no extra request is made. The zero value (false) means vetted.
	Unvetted bool
}

type SchemaAchievement struct {
	APIName string
	Name    string
}

type PlayerAchievement struct {
	APIName    string
	Achieved   bool
	UnlockTime *int64
}

// AchievementSet is one achievement set (groupid) of a game from IPlayerService/GetGameAchievements.
// GroupID 0 is the base game set. DLCAppID is non-zero when the set is bound to a DLC.
type AchievementSet struct {
	GroupID                int64
	Name                   string
	DLCAppID               int64
	Order                  int
	Archived               bool
	DeveloperOnly          bool
	Public                 bool
	TotalAchievements      int
	CompletionAchievements int
}

// SetAchievement is one achievement from IPlayerService/GetGameAchievements.
// Key is the internal_key used by GetUserAchievements.
type SetAchievement struct {
	InternalName  string
	Key           int64
	GroupID       int64
	Archived      bool
	GlobalPercent *float64
}

// GameAchievements is the schema of a game: all achievements (every set) and set metadata.
// An empty value (no Achievements, no Sets) means Steam reported no schema (EResult 42).
type GameAchievements struct {
	Achievements  []SetAchievement
	Sets          []AchievementSet
	SchemaVersion int
}

// UserAchievements lists the unlocked achievements of one player. Locked achievements are absent.
type UserAchievements struct {
	Unlocked map[int64]*int64 // internal_key -> unlock_time (nil when Steam sent 0)
	Groups   map[int64]bool   // groupids present in the user response
	// NotAchievable marks groupids present in the user response with is_achievable:false. Steam keeps an unowned
	// DLC's group in the response with that flag, so presence alone does not prove ownership. Absent flag => not marked.
	NotAchievable map[int64]bool
}

func New(apiKey string) *Client {
	return &Client{APIKey: apiKey, BaseURL: defaultBaseURL, HTTPClient: &http.Client{Timeout: 30 * time.Second}}
}

// SetRetryBackoff replaces the delay before each retry attempt (attempt is 1-based). A nil fn restores
// the default exponential backoff with jitter. Callers in tests use it to exercise retryable statuses
// without sleeping; production code does not call it.
func (c *Client) SetRetryBackoff(fn func(attempt int) time.Duration) {
	c.retryBackoff = fn
}

// errAPIKeyAsProfileInput is returned without sending a request when the profile input, or the vanity name
// decoded from it, holds the API key.
var errAPIKeyAsProfileInput = usererr.New("This looks like your Steam Web API key. Enter your profile URL, SteamID64 or custom name instead.")

// msgNoVanityMatch is the sentence for a custom name that matches no profile. It is a constant on purpose: the typed
// name is never echoed, so a SteamID64 typed as a /id/ value cannot reach the UI or the sync history. Steam's own
// message for the same miss goes to the log only.
const msgNoVanityMatch = "No Steam profile matches that custom name."

// errNoVanityMatch is the ResolveVanityURL result when Steam sends no message.
var errNoVanityMatch = usererr.New(msgNoVanityMatch)

// minGuardedKeyLen skips the input guard for keys too short to be real (real keys are 32 characters),
// where a substring match would reject ordinary input.
const minGuardedKeyLen = 8

// inputContainsAPIKey reports whether input holds the API key, ignoring case.
func (c *Client) inputContainsAPIKey(input string) bool {
	if len(c.APIKey) < minGuardedKeyLen {
		return false
	}
	return strings.Contains(strings.ToLower(input), strings.ToLower(c.APIKey))
}

// communityLinkPrefixes are the scheme-less starts of a Steam community link, lower case.
var communityLinkPrefixes = []string{"steamcommunity.com/", "www.steamcommunity.com/"}

// withHTTPSScheme adds https:// to a scheme-less community link (steamcommunity.com/id/name) so url.Parse sees a
// host. Any other input is returned unchanged, so a bare vanity name or SteamID64 keeps its path. It runs after the
// API key guard, which checks the raw input.
func withHTTPSScheme(value string) string {
	lower := strings.ToLower(value)
	for _, prefix := range communityLinkPrefixes {
		if strings.HasPrefix(lower, prefix) {
			return "https://" + value
		}
	}
	return value
}

func (c *Client) ResolveProfileInput(ctx context.Context, input string) (string, error) {
	value := strings.TrimSpace(input)
	if value == "" {
		return "", usererr.New("Enter a Steam profile URL, SteamID64 or custom name.")
	}
	if c.inputContainsAPIKey(value) {
		return "", errAPIKeyAsProfileInput
	}
	if steamID64Regexp.MatchString(value) {
		return value, nil
	}
	if parsed, err := url.Parse(withHTTPSScheme(value)); err == nil && parsed.Host != "" {
		parts := pathParts(parsed.Path)
		for i, part := range parts {
			switch part {
			case "profiles":
				if i+1 < len(parts) && steamID64Regexp.MatchString(parts[i+1]) {
					return parts[i+1], nil
				}
			case "id":
				if i+1 < len(parts) {
					return c.ResolveVanityURL(ctx, parts[i+1])
				}
			}
		}
		return "", usererr.New("Enter a profile link like steamcommunity.com/profiles/<number> or steamcommunity.com/id/<name>.")
	}
	return c.ResolveVanityURL(ctx, value)
}

func (c *Client) ResolveVanityURL(ctx context.Context, vanity string) (string, error) {
	// Every key-bearing input ends up here after URL decoding, so the guard repeats on the decoded name.
	if c.inputContainsAPIKey(vanity) {
		return "", errAPIKeyAsProfileInput
	}
	var payload struct {
		Response struct {
			Success int    `json:"success"`
			SteamID string `json:"steamid"`
			Message string `json:"message"`
		} `json:"response"`
	}
	q := url.Values{"key": {c.APIKey}, "vanityurl": {vanity}}
	if err := c.getJSON(ctx, "/ISteamUser/ResolveVanityURL/v1/", q, &payload); err != nil {
		return "", err
	}
	if payload.Response.Success != 1 || payload.Response.SteamID == "" {
		if payload.Response.Message != "" {
			return "", usererr.Wrap(msgNoVanityMatch, errors.New(c.redactText(payload.Response.Message)))
		}
		return "", errNoVanityMatch
	}
	return payload.Response.SteamID, nil
}

func (c *Client) GetPlayerSummary(ctx context.Context, steamID64 string) (PlayerSummary, error) {
	var payload struct {
		Response struct {
			Players []struct {
				SteamID      string `json:"steamid"`
				PersonaName  string `json:"personaname"`
				AvatarFull   string `json:"avatarfull"`
				AvatarMedium string `json:"avatarmedium"`
			} `json:"players"`
		} `json:"response"`
	}
	q := url.Values{"key": {c.APIKey}, "steamids": {steamID64}}
	if err := c.getJSON(ctx, "/ISteamUser/GetPlayerSummaries/v2/", q, &payload); err != nil {
		return PlayerSummary{}, err
	}
	if len(payload.Response.Players) == 0 {
		return PlayerSummary{}, usererr.New("No Steam profile was found for that account.")
	}
	p := payload.Response.Players[0]
	avatar := p.AvatarFull
	if avatar == "" {
		avatar = p.AvatarMedium
	}
	return PlayerSummary{SteamID64: p.SteamID, DisplayName: p.PersonaName, AvatarURL: avatar}, nil
}

// ownedGamesResponse is the IPlayerService/GetOwnedGames payload. GameCount is nil when Steam omits it.
type ownedGamesResponse struct {
	Response struct {
		GameCount *int `json:"game_count"`
		Games     []struct {
			AppID           int64  `json:"appid"`
			Name            string `json:"name"`
			PlaytimeForever int    `json:"playtime_forever"`
			CapsuleFilename string `json:"capsule_filename"`
		} `json:"games"`
	} `json:"response"`
}

// getOwnedGamesList requests one GetOwnedGames list. includePlayedFree=true asks for the full library
// (purchased games plus games played for free); false asks only for the games the account purchased.
// skipUnvetted is sent as skip_unvetted_apps. Callers pass Client.SkipUnvettedApps for the library lists, so
// by default Steam hides nothing (skip_unvetted_apps=false); the vetted list passes true.
func (c *Client) getOwnedGamesList(ctx context.Context, steamID64 string, includePlayedFree, skipUnvetted bool) (ownedGamesResponse, error) {
	var payload ownedGamesResponse
	// include_extended_appinfo adds capsule_filename. language is deliberately not set: with a language,
	// Steam returns localized art file names for some games.
	q := url.Values{"key": {c.APIKey}, "steamid": {steamID64}, "include_appinfo": {"true"}, "include_extended_appinfo": {"true"}, "include_played_free_games": {strconv.FormatBool(includePlayedFree)}, "skip_unvetted_apps": {strconv.FormatBool(skipUnvetted)}, "format": {"json"}}
	if _, err := c.fetchJSON(ctx, "/IPlayerService/GetOwnedGames/v0001/", q, &payload, fetchOptions{maxBytes: maxOwnedGamesResponseBytes}); err != nil {
		return ownedGamesResponse{}, err
	}
	return payload, nil
}

// checkOwnedGamesList rejects an unusable GetOwnedGames answer. A response with neither games nor game_count
// is unusable; so is a non-zero game_count with no games. An explicit game_count of 0 with an empty or missing
// games list is a valid empty library.
func checkOwnedGamesList(r ownedGamesResponse, unavailable, incomplete string) error {
	if r.Response.Games == nil && r.Response.GameCount == nil {
		return usererr.New(unavailable)
	}
	if r.Response.GameCount != nil && *r.Response.GameCount > 0 && len(r.Response.Games) == 0 {
		return usererr.New(incomplete)
	}
	return nil
}

// GetOwnedGames returns the library. It makes up to three requests:
//  1. the full list (played free games included, skip_unvetted_apps per Client.SkipUnvettedApps);
//  2. the purchased list (played-free games excluded) used to set OwnedGame.Purchased;
//  3. only when SkipUnvettedApps is unset: the vetted list (skip_unvetted_apps=true) used to set OwnedGame.Unvetted.
//
// Any failing request fails the call. With ExcludePlayedFreeGames set, the full list is requested without
// played free games, which already is the purchased list: request 2 is skipped and every game is Purchased.
// With SkipUnvettedApps set, the library already excludes unvetted apps: request 3 is skipped and no game is Unvetted.
// An explicit empty vetted list (game_count 0) is a valid answer: every game is then Unvetted. Unusable answers
// (a bare `{"response":{}}`, an incomplete list) fail the call via checkOwnedGamesList.
func (c *Client) GetOwnedGames(ctx context.Context, steamID64 string) ([]OwnedGame, error) {
	full, err := c.getOwnedGamesList(ctx, steamID64, !c.ExcludePlayedFreeGames, c.SkipUnvettedApps)
	if err != nil {
		return nil, err
	}
	if err := checkOwnedGamesList(full, "Steam did not return your game list. Your profile's game details may be private.", "Steam returned an incomplete game list. Try again later."); err != nil {
		return nil, err
	}
	purchasedAll := c.ExcludePlayedFreeGames
	purchased := make(map[int64]bool)
	if !purchasedAll {
		purchasedList, err := c.getOwnedGamesList(ctx, steamID64, false, c.SkipUnvettedApps)
		if err != nil {
			return nil, err
		}
		// Checked like the full list: a glitched or throttled `{"response":{}}` must not read as "no purchases",
		// which would clear every purchased flag. A genuinely empty purchased list still carries game_count.
		if err := checkOwnedGamesList(purchasedList, "Steam did not return your purchased games. Try again later.", "Steam returned an incomplete list of purchased games. Try again later."); err != nil {
			return nil, err
		}
		for _, g := range purchasedList.Response.Games {
			purchased[g.AppID] = true
		}
	}
	allVetted := c.SkipUnvettedApps
	vetted := make(map[int64]bool)
	if !allVetted {
		// Same played-free setting as the full list, so the vetted membership covers every game in it.
		vettedList, err := c.getOwnedGamesList(ctx, steamID64, !c.ExcludePlayedFreeGames, true)
		if err != nil {
			return nil, err
		}
		// Checked like the other lists: an unusable answer must not read as "nothing vetted".
		if err := checkOwnedGamesList(vettedList, "Steam did not return the list of reviewed games. Try again later.", "Steam returned an incomplete list of reviewed games. Try again later."); err != nil {
			return nil, err
		}
		for _, g := range vettedList.Response.Games {
			vetted[g.AppID] = true
		}
	}
	games := make([]OwnedGame, 0, len(full.Response.Games))
	for _, g := range full.Response.Games {
		name := strings.TrimSpace(g.Name)
		if name == "" {
			name = fmt.Sprintf("App %d", g.AppID)
		}
		games = append(games, OwnedGame{
			AppID:           g.AppID,
			Name:            name,
			PlaytimeForever: g.PlaytimeForever,
			CapsuleFilename: strings.TrimSpace(g.CapsuleFilename),
			Purchased:       purchasedAll || purchased[g.AppID],
			Unvetted:        !allVetted && !vetted[g.AppID],
		})
	}
	return games, nil
}

func (c *Client) GetSchemaForGame(ctx context.Context, appID int64) ([]SchemaAchievement, error) {
	var payload struct {
		Game struct {
			AvailableGameStats struct {
				Achievements []struct {
					Name        string `json:"name"`
					DisplayName string `json:"displayName"`
				} `json:"achievements"`
			} `json:"availableGameStats"`
		} `json:"game"`
	}
	q := url.Values{"key": {c.APIKey}, "appid": {strconv.FormatInt(appID, 10)}, "l": {"english"}, "format": {"json"}}
	if err := c.getJSON(ctx, "/ISteamUserStats/GetSchemaForGame/v2/", q, &payload); err != nil {
		return nil, err
	}
	ach := make([]SchemaAchievement, 0, len(payload.Game.AvailableGameStats.Achievements))
	for _, a := range payload.Game.AvailableGameStats.Achievements {
		if a.Name != "" {
			ach = append(ach, SchemaAchievement{APIName: a.Name, Name: a.DisplayName})
		}
	}
	return ach, nil
}

func (c *Client) GetPlayerAchievements(ctx context.Context, steamID64 string, appID int64) ([]PlayerAchievement, error) {
	var payload struct {
		PlayerStats struct {
			Success      any    `json:"success"`
			Error        string `json:"error"`
			Achievements []struct {
				APIName    string       `json:"apiname"`
				Name       string       `json:"name"`
				Achieved   flexibleBool `json:"achieved"`
				UnlockTime flexibleInt  `json:"unlocktime"`
			} `json:"achievements"`
		} `json:"playerstats"`
	}
	q := url.Values{"key": {c.APIKey}, "steamid": {steamID64}, "appid": {strconv.FormatInt(appID, 10)}, "l": {"english"}, "format": {"json"}}
	if err := c.getJSON(ctx, "/ISteamUserStats/GetPlayerAchievements/v1/", q, &payload); err != nil {
		return nil, err
	}
	if !successValue(payload.PlayerStats.Success) && len(payload.PlayerStats.Achievements) == 0 {
		if payload.PlayerStats.Error != "" {
			return nil, usererr.Wrap("Steam did not provide achievements for this game.", errors.New(c.redactText(payload.PlayerStats.Error)))
		}
		return nil, ErrNoAchievementsReturned
	}
	ach := make([]PlayerAchievement, 0, len(payload.PlayerStats.Achievements))
	for _, a := range payload.PlayerStats.Achievements {
		apiName := a.APIName
		if apiName == "" {
			apiName = a.Name
		}
		var unlock *int64
		if a.UnlockTime > 0 {
			v := int64(a.UnlockTime)
			unlock = &v
		}
		ach = append(ach, PlayerAchievement{APIName: apiName, Achieved: bool(a.Achieved), UnlockTime: unlock})
	}
	return ach, nil
}

func (c *Client) GetGlobalAchievementPercentages(ctx context.Context, appID int64) (map[string]float64, error) {
	var payload struct {
		AchievementPercentages struct {
			Achievements []struct {
				Name    string        `json:"name"`
				Percent flexibleFloat `json:"percent"`
			} `json:"achievements"`
		} `json:"achievementpercentages"`
	}
	q := url.Values{"gameid": {strconv.FormatInt(appID, 10)}, "format": {"json"}}
	if err := c.getJSON(ctx, "/ISteamUserStats/GetGlobalAchievementPercentagesForApp/v0002/", q, &payload); err != nil {
		return nil, err
	}
	values := make(map[string]float64, len(payload.AchievementPercentages.Achievements))
	for _, a := range payload.AchievementPercentages.Achievements {
		values[a.Name] = float64(a.Percent)
	}
	return values, nil
}

// EResult values returned in the x-eresult header by IPlayerService endpoints.
const (
	eresultOK      = 1
	eresultNoMatch = 42
)

// ErrNoAchievementsReturned is the user-facing error for an achievement answer that carries no data. The syncer
// returns it too, when Steam sends an empty schema for an app whose data is already stored. It is one shared value:
// its text is the same sentence wherever it is shown.
var ErrNoAchievementsReturned = usererr.New("Steam did not return achievements for this game. Try again later.")

// HTTPStatusError is a non-2xx Steam response. Code is the HTTP status code. Error() text is
// unchanged from the earlier string errors; callers classify with errors.As, not by message.
type HTTPStatusError struct {
	Path    string
	Code    int
	Status  string // resp.Status, e.g. "404 Not Found"
	body    string // trimmed response body, shown only for non-retryable statuses
	hasBody bool
}

func (e *HTTPStatusError) Error() string {
	if e.hasBody {
		return fmt.Sprintf("Steam API %s returned %s: %s", e.Path, e.Status, e.body)
	}
	return fmt.Sprintf("Steam API %s returned %s", e.Path, e.Status)
}

// EResultError is an IPlayerService x-eresult other than 0, 1 and 42. Code is the EResult value.
type EResultError struct {
	Path string
	Code int
}

func (e *EResultError) Error() string {
	return fmt.Sprintf("Steam API %s returned eresult %d", e.Path, e.Code)
}

// GetGameAchievements returns the achievement schema and set metadata for a game.
// EResult 42 (no schema) yields an empty GameAchievements and no error.
func (c *Client) GetGameAchievements(ctx context.Context, appID int64) (GameAchievements, error) {
	var payload struct {
		Response struct {
			SchemaVersion int `json:"schema_version"`
			Achievements  []struct {
				InternalName          string         `json:"internal_name"`
				InternalKey           int64          `json:"internal_key"`
				GroupID               int64          `json:"groupid"`
				Archived              bool           `json:"archived"`
				PlayerPercentUnlocked *flexibleFloat `json:"player_percent_unlocked"`
			} `json:"achievements"`
			Groups []struct {
				GroupID                int64  `json:"groupid"`
				LocalizedName          string `json:"localized_name"`
				DLCAppID               int64  `json:"dlcappid"`
				Archived               bool   `json:"archived"`
				DeveloperOnly          bool   `json:"developeronly"`
				Order                  int    `json:"order"`
				IsPublic               *bool  `json:"ispublic"`
				TotalAchievements      int    `json:"total_achievements"`
				CompletionAchievements int    `json:"completion_achievements"`
			} `json:"groups"`
		} `json:"response"`
	}
	q := url.Values{"key": {c.APIKey}, "appid": {strconv.FormatInt(appID, 10)}, "language": {"english"}, "format": {"json"}}
	code, err := c.getJSONWithEResult(ctx, "/IPlayerService/GetGameAchievements/v1/", q, &payload)
	if err != nil {
		return GameAchievements{}, err
	}
	if code == eresultNoMatch {
		return GameAchievements{}, nil
	}
	result := GameAchievements{
		SchemaVersion: payload.Response.SchemaVersion,
		Achievements:  make([]SetAchievement, 0, len(payload.Response.Achievements)),
		Sets:          make([]AchievementSet, 0, len(payload.Response.Groups)),
	}
	for _, a := range payload.Response.Achievements {
		if a.InternalName == "" {
			continue
		}
		ach := SetAchievement{InternalName: a.InternalName, Key: a.InternalKey, GroupID: a.GroupID, Archived: a.Archived}
		if a.PlayerPercentUnlocked != nil {
			v := float64(*a.PlayerPercentUnlocked)
			ach.GlobalPercent = &v
		}
		result.Achievements = append(result.Achievements, ach)
	}
	for _, g := range payload.Response.Groups {
		public := true
		if g.IsPublic != nil {
			public = *g.IsPublic
		}
		result.Sets = append(result.Sets, AchievementSet{
			GroupID:                g.GroupID,
			Name:                   g.LocalizedName,
			DLCAppID:               g.DLCAppID,
			Order:                  g.Order,
			Archived:               g.Archived,
			DeveloperOnly:          g.DeveloperOnly,
			Public:                 public,
			TotalAchievements:      g.TotalAchievements,
			CompletionAchievements: g.CompletionAchievements,
		})
	}
	return result, nil
}

// GetUserAchievements returns the unlocked achievements, present groupids, and is_achievable:false groupids of a
// player for one game. Locked achievements are not listed by Steam. EResult 42 yields empty maps and no error.
func (c *Client) GetUserAchievements(ctx context.Context, steamID64 string, appID int64) (UserAchievements, error) {
	var payload struct {
		Response struct {
			Achievements []struct {
				InternalKey int64        `json:"internal_key"`
				Unlocked    flexibleBool `json:"unlocked"`
				UnlockTime  flexibleInt  `json:"unlock_time"`
			} `json:"achievements"`
			Groups []struct {
				GroupID      int64             `json:"groupid"`
				IsAchievable notAchievableFlag `json:"is_achievable"`
			} `json:"groups"`
		} `json:"response"`
	}
	q := url.Values{"key": {c.APIKey}, "steamid": {steamID64}, "appid": {strconv.FormatInt(appID, 10)}, "format": {"json"}}
	result := UserAchievements{Unlocked: map[int64]*int64{}, Groups: map[int64]bool{}, NotAchievable: map[int64]bool{}}
	code, err := c.getJSONWithEResult(ctx, "/IPlayerService/GetUserAchievements/v1/", q, &payload)
	if err != nil {
		return UserAchievements{}, err
	}
	if code == eresultNoMatch {
		return result, nil
	}
	for _, a := range payload.Response.Achievements {
		if !bool(a.Unlocked) {
			continue
		}
		var unlock *int64
		if a.UnlockTime > 0 {
			v := int64(a.UnlockTime)
			unlock = &v
		}
		result.Unlocked[a.InternalKey] = unlock
	}
	for _, g := range payload.Response.Groups {
		result.Groups[g.GroupID] = true
		if bool(g.IsAchievable) {
			result.NotAchievable[g.GroupID] = true
		}
	}
	return result, nil
}

// Response body caps. maxResponseBytes applies to every endpoint except GetOwnedGames, whose library answer with
// extended app info can exceed 4 MiB. A 2xx body over its cap fails with an unreadable-response error and is never
// shown. errorBodyLogLimit caps the body text kept on a non-2xx HTTPStatusError, whatever the 2xx cap.
const (
	maxResponseBytes           = 4 << 20
	maxOwnedGamesResponseBytes = 64 << 20
	errorBodyLogLimit          = 4 << 10
)

// maxRetryAfter caps one Retry-After value (parseRetryAfter). retryAfterBudget caps the total of the Retry-After
// waits in one fetchJSON call, so a server cannot stall a sync: with 4 attempts, three 429s of Retry-After: 60 wait
// 60 s in all, and the later waits use the backoff.
const (
	maxRetryAfter    = 60 * time.Second
	retryAfterBudget = 60 * time.Second
)

// fetchOptions selects how fetchJSON reads one endpoint.
type fetchOptions struct {
	checkEResult bool  // act on the x-eresult header (see getJSONWithEResult)
	maxBytes     int64 // body cap; a larger body is an error. 0 or less means maxResponseBytes
}

func (c *Client) getJSON(ctx context.Context, path string, q url.Values, target any) error {
	_, err := c.fetchJSON(ctx, path, q, target, fetchOptions{maxBytes: maxResponseBytes})
	return err
}

// getJSONWithEResult is getJSON plus x-eresult header handling: 0/1 decode the body,
// 42 returns (42, nil) without decoding, any other value is an error.
func (c *Client) getJSONWithEResult(ctx context.Context, path string, q url.Values, target any) (int, error) {
	return c.fetchJSON(ctx, path, q, target, fetchOptions{checkEResult: true, maxBytes: maxResponseBytes})
}

// fetchJSON performs the request with up to 4 attempts. A retryable failure waits (Retry-After on a 429, else
// the backoff) and tries again; any other failure returns at once. The Retry-After waits of one call share
// retryAfterBudget: once it is spent, a 429 waits the backoff instead.
func (c *Client) fetchJSON(ctx context.Context, path string, q url.Values, target any, opts fetchOptions) (int, error) {
	endpoint := c.endpoint(path, q)
	var lastErr error
	var retryAfter, retryAfterSpent time.Duration
	for attempt := range 4 {
		wait := retryAfter
		if wait > 0 {
			wait = min(wait, retryAfterBudget-retryAfterSpent)
			if wait <= 0 {
				wait = 0 // budget spent: fall back to the backoff
			}
			retryAfterSpent += wait
		}
		if err := c.waitRetry(ctx, attempt, wait); err != nil {
			return 0, err
		}
		retryAfter = 0
		res, err := c.getJSONBody(ctx, path, endpoint, opts.maxBytes)
		if err != nil {
			lastErr = err
			if !res.retryable {
				return 0, err
			}
			retryAfter = res.retryAfter
			continue
		}
		if !opts.checkEResult {
			return 0, decodeJSONBody(path, res.body, target)
		}
		code, err := parseEResult(path, res.eresult)
		if err != nil {
			return 0, err
		}
		switch code {
		case 0, eresultOK:
			return code, decodeJSONBody(path, res.body, target)
		case eresultNoMatch:
			return code, nil
		default:
			return code, &EResultError{Path: path, Code: code}
		}
	}
	return 0, lastErr
}

// parseEResult reads the x-eresult header. A missing header is treated as 0 (not reported).
func parseEResult(path, header string) (int, error) {
	header = strings.TrimSpace(header)
	if header == "" {
		return 0, nil
	}
	code, err := strconv.Atoi(header)
	if err != nil {
		return 0, &badResponseError{msg: fmt.Sprintf("Steam API %s returned invalid x-eresult %q", path, header)}
	}
	return code, nil
}

// badResponseError is a Steam response the client could not read: a body that does not decode, or an x-eresult
// header that is not an integer. Error() text is the earlier message; UserMessage uses the type, not the text.
type badResponseError struct {
	msg string
	err error // the decoder error, nil for the header case
}

func (e *badResponseError) Error() string { return e.msg }

func (e *badResponseError) Unwrap() error { return e.err }

// bodyReadError is a failure reading a response body after its status was received, a transport failure.
// Error() is the underlying read error's text with the key and IDs redacted (text); Unwrap keeps the original
// chain for errors.Is.
type bodyReadError struct {
	err  error
	text string // empty means err.Error()
}

func (e *bodyReadError) Error() string {
	if e.text != "" {
		return e.text
	}
	return e.err.Error()
}

func (e *bodyReadError) Unwrap() error { return e.err }

func (c *Client) endpoint(path string, q url.Values) string {
	base := strings.TrimRight(c.BaseURL, "/")
	separator := "?"
	if strings.Contains(path, "?") {
		separator = "&"
	}
	return base + path + separator + q.Encode()
}

// waitRetry waits before attempt (0-based; attempt 0 never waits). retryAfter is the server's Retry-After wait
// for the previous attempt, 0 when there was none; it replaces the backoff. A non-positive wait skips the sleep.
func (c *Client) waitRetry(ctx context.Context, attempt int, retryAfter time.Duration) error {
	if attempt == 0 {
		return nil
	}
	d := retryAfter
	if d <= 0 {
		d = c.retryDelay(attempt)
	}
	if d <= 0 {
		return nil
	}
	sleep := c.retrySleep
	if sleep == nil {
		sleep = sleepContext
	}
	return sleep(ctx, d)
}

// sleepContext waits d, or returns ctx.Err() as soon as ctx is done.
func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// bodyAttempt is the outcome of one GET in fetchJSON. retryable and retryAfter matter only when getJSONBody
// returns an error. retryAfter is the wait a 429 Retry-After header asked for, 0 when absent or invalid.
type bodyAttempt struct {
	body       []byte
	eresult    string // x-eresult header value, may be empty
	retryable  bool
	retryAfter time.Duration
}

// getJSONBody performs one GET and reads at most maxBytes of body (maxResponseBytes when maxBytes is 0 or less).
// Order of checks: a read failure first; then a retryable status; then a non-2xx status, whose log text is the first
// errorBodyLogLimit bytes of the body and which never fails on size; only then, for a 2xx answer, a body over
// maxBytes, a non-retryable badResponseError with no body text. A non-2xx body is read only up to errorBodyWindow,
// whatever maxBytes is. A body read that fails is retried unless the request context is done, so a read that times
// out while the context is live (the HTTP client's 30 s timeout) is retried too.
func (c *Client) getJSONBody(ctx context.Context, path, endpoint string, maxBytes int64) (bodyAttempt, error) {
	if maxBytes <= 0 {
		maxBytes = maxResponseBytes
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return bodyAttempt{}, c.redactURLError(err)
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return bodyAttempt{retryable: ctx.Err() == nil}, c.redactURLError(err)
	}
	var retryAfter time.Duration
	if resp.StatusCode == http.StatusTooManyRequests {
		retryAfter = parseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
	}
	eresult := resp.Header.Get("x-eresult")
	// A 2xx body reads one byte past the cap, so an oversize body is detected. A non-2xx body reads only its log window.
	readLimit := maxBytes + 1
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		readLimit = int64(c.errorBodyWindow())
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, readLimit))
	resp.Body.Close()
	if readErr != nil {
		// Decided by the request context alone: a timeout or reset during the read is transient while ctx is live.
		return bodyAttempt{retryable: ctx.Err() == nil, retryAfter: retryAfter}, &bodyReadError{err: readErr, text: c.redactText(readErr.Error())}
	}
	if retryableSteamStatus(resp.StatusCode) {
		return bodyAttempt{retryable: true, retryAfter: retryAfter}, &HTTPStatusError{Path: path, Code: resp.StatusCode, Status: resp.Status}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Two steps keep a secret out of the log text. First tornTail drops the raw bytes the window may have cut
		// (a secret token split at readLimit, a partial rune), before any trimming or redaction shifts positions.
		// Then the rest is trimmed, redacted whole and cut to errorBodyLogLimit, so no fragment of a whole secret
		// can be left at the cut.
		text := cutBytes(c.redactBody(strings.TrimSpace(string(c.tornTail(body, readLimit)))), errorBodyLogLimit)
		return bodyAttempt{}, &HTTPStatusError{Path: path, Code: resp.StatusCode, Status: resp.Status, body: text, hasBody: true}
	}
	if int64(len(body)) > maxBytes {
		return bodyAttempt{}, &badResponseError{msg: fmt.Sprintf("Steam API %s response is larger than %d bytes", path, maxBytes)}
	}
	return bodyAttempt{body: body, eresult: eresult}, nil
}

// parseRetryAfter reads a Retry-After header value, in delay-seconds or as an HTTP-date relative to now. It returns
// the wait capped at maxRetryAfter. It returns 0 for an empty, zero, past or invalid value, so the caller uses the
// normal backoff.
func parseRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if isDigits(value) {
		secs, err := strconv.ParseInt(value, 10, 64)
		if err != nil || secs >= int64(maxRetryAfter/time.Second) {
			return maxRetryAfter
		}
		if secs <= 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	when, err := http.ParseTime(value)
	if err != nil {
		return 0
	}
	d := when.Sub(now)
	if d <= 0 {
		return 0
	}
	return min(d, maxRetryAfter)
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// queryIdentityParam matches the query parameters of a Steam request URL that carry the API key or a profile
// identifier: key, steamid, steamids and vanityurl, in any letter case. The name follows a '?' or '&', an HTML
// escaped '&amp;' (matched by ';'), or a JSON escaped '\u0026'. The value runs up to the next '&', '#', '\',
// whitespace, quote or angle bracket, so a request URL quoted in an HTML or JSON body does not take the text after
// it. The whole (possibly percent-encoded) value is matched, so only the value is replaced and the name, like appid,
// is kept.
var queryIdentityParam = regexp.MustCompile(`(?i)((?:[?&;]|\\u0026)(?:key|steamids?|vanityurl)=)[^&#\\\s"'<>]*`)

// steamID64Text matches a bare SteamID64 (an individual account in universe 1) anywhere in text. The prefix is
// 76561, not 7656119: accounts created later have IDs from 76561200000000000 up. The \b word boundaries are
// required: an ID glued to a letter, digit or underscore is not matched, so an ID inside percent-encoded JSON
// (%2276561...%22) is missed. All current requests send IDs only in plain steamid/steamids params, which
// queryIdentityParam covers. A future request that embeds IDs in encoded JSON needs an explicit rule. Appids and
// unix times are never 17 digits, so they are not matched.
var steamID64Text = regexp.MustCompile(`\b76561\d{12}\b`)

// keyLikeText matches any run of 32 or more hex digits, in any letter case. A Steam Web API key is 32 hex digits. The
// whole run is matched, so a key glued to other hex digits, or a longer hex value such as a 40-hex icon hash, leaves no
// hex tail in the log. It has no word boundaries, because a key that follows a letter (for example "key" followed by
// hex) has none. It is used only where the key is not known, by RedactSecrets; a key of a known Client is removed by
// redactText in its own forms.
var keyLikeText = regexp.MustCompile(`(?i)[0-9a-f]{32,}`)

// redactIdentifiers replaces the values of the key, steamid, steamids and vanityurl query parameters and any bare
// SteamID64 in s. It is the part of redactText that needs no Client.
func redactIdentifiers(s string) string {
	s = queryIdentityParam.ReplaceAllString(s, "${1}REDACTED")
	return steamID64Text.ReplaceAllString(s, "REDACTED")
}

// RedactSecrets removes secrets from s by pattern, for text whose key is not known to the caller. It is the scrub for
// log text whose key the caller does not have: panic logs (callBound), app error logs (logText) and the per-game sync
// failure log (internal/syncer). It applies the identifier rules of redactText and also replaces any run of 32 or more
// hex digits, the shape of a Steam Web API key, with REDACTED. So a hex value that is not a key, such as a 40-hex
// hash, also shows REDACTED in a log. Use it only on logs, never on text the user reads.
func RedactSecrets(s string) string {
	return keyLikeText.ReplaceAllString(redactIdentifiers(s), "REDACTED")
}

// redactText removes the API key and profile identifiers from text that may carry a request URL, a response body
// or user input. It replaces the values of the key, steamid, steamids and vanityurl query parameters and any bare
// SteamID64. The API key is also replaced wherever it appears, in raw, query-escaped and path-escaped form, because
// a user can type the key as profile input and it then travels in other parameters and in messages that echo it.
// Identifiers are redacted here rather than only in URL errors because the other callers carry them too: a
// response body can echo the request URL (TestHTTPStatusErrorBodyRedactsAPIKey models this), Steam's message can
// echo the input, and the vanity fallback echoes a typed /id/ value that may be a SteamID64. Names, appids and
// timestamps are not matched by these patterns and are kept.
func (c *Client) redactText(s string) string {
	s = redactIdentifiers(s)
	if c.APIKey == "" {
		return s
	}
	for _, form := range []string{url.QueryEscape(c.APIKey), url.PathEscape(c.APIKey), c.APIKey} {
		s = regexp.MustCompile("(?i)"+regexp.QuoteMeta(form)).ReplaceAllString(s, "REDACTED")
	}
	return s
}

// redactURLError redacts a copy of the URL of a *url.Error (as returned by Client.Do and
// NewRequestWithContext) with redactText, so the key and the SteamID64/vanity query values are gone. Op and Err
// are kept so errors.Is/As and Timeout() still see the original cause. Other errors, including nil, are returned
// unchanged.
func (c *Client) redactURLError(err error) error {
	urlErr, ok := err.(*url.Error)
	if !ok {
		return err
	}
	redacted := *urlErr
	redacted.URL = c.redactText(urlErr.URL)
	return &redacted
}

// redactBody removes the API key and profile identifiers from a non-2xx response body, which may echo the request.
func (c *Client) redactBody(body string) string {
	return c.redactText(body)
}

// errorBodyWindow is how many bytes of a non-2xx body are read and redacted: errorBodyLogLimit plus the key length
// and 32 more. Any key or SteamID64 that starts before the log cut then ends inside the window, so redaction removes
// it whole before the cut. One the window itself cuts is removed by tornTail first.
func (c *Client) errorBodyWindow() int {
	return errorBodyLogLimit + len(c.APIKey) + 32
}

// cutBytes returns the first n bytes of s, or fewer so the cut does not split a UTF-8 sequence.
func cutBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// tornTail returns body without the bytes a read stopped at readLimit may have split. A body shorter than readLimit
// was read whole and is returned unchanged. Otherwise the source may run on past the limit, so the bytes at the end
// are dropped: a partial trailing UTF-8 rune, then the whole trailing run of secret-token bytes (secretTokenBytes),
// then a partial rune the run exposed. A secret token cut at the limit has its in-body head in that run, so the head
// goes too. A run is removed whole, never from its middle, so a complete token ending at the run is not left as a
// fragment either. Removing the run may drop more text than the secret; that is accepted.
func (c *Client) tornTail(body []byte, readLimit int64) []byte {
	if int64(len(body)) < readLimit {
		return body
	}
	body = dropPartialRune(body)
	secret := c.secretTokenBytes()
	end := len(body)
	for end > 0 && secret[body[end-1]] {
		end--
	}
	// The strip can stop on the continuation byte of a rune whose lead is not a token byte (key "ж" is D0 B6, so
	// "Ѷ" = D1 B6 loses B6 and keeps D1). That exposes a partial rune, which is cut here. One more cut is enough:
	// the byte it leaves is not part of a secret, since a secret head is contiguous with the body end and no
	// non-token byte lies inside it.
	return dropPartialRune(body[:end])
}

// dropPartialRune cuts a trailing incomplete UTF-8 rune from b. It looks back at most utf8.UTFMax bytes for the start
// of the last rune, and cuts there when that rune is not complete. Otherwise b is returned unchanged.
func dropPartialRune(b []byte) []byte {
	for i := len(b) - 1; i >= 0 && i >= len(b)-utf8.UTFMax; i-- {
		if utf8.RuneStart(b[i]) {
			if !utf8.FullRune(b[i:]) {
				return b[:i]
			}
			break
		}
	}
	return b
}

// secretTokenBytes returns the bytes that can belong to a secret token: every byte isSecretTokenByte accepts, plus
// every raw byte of the client's API key. The key bytes matter because a key may hold characters such as '.', '~',
// ':', '/', '=' or '"' that a bare token does not. The query-escaped and path-escaped forms of the key add no byte:
// an escaped byte is '%', '+' or an uppercase hex digit, all already in isSecretTokenByte, and every other byte of
// those forms is copied unchanged from the raw key. An empty key adds nothing, and a hex key adds nothing new, since
// its bytes are already letters and digits.
func (c *Client) secretTokenBytes() [256]bool {
	var set [256]bool
	for b := range set {
		set[b] = isSecretTokenByte(byte(b))
	}
	for i := 0; i < len(c.APIKey); i++ {
		set[c.APIKey[i]] = true
	}
	return set
}

// isSecretTokenByte reports whether b can belong to a bare secret or its escaped form: an ASCII letter or digit, or
// one of '%', '+', '-', '_' and '\' (percent escapes, a space as '+', URL-safe characters, JSON escapes). '=', '&',
// '?' and other separators are not in the set, so the name of a query parameter is never removed with its value.
// secretTokenBytes adds the bytes of the stored API key on top of this set.
func isSecretTokenByte(b byte) bool {
	switch {
	case 'a' <= b && b <= 'z', 'A' <= b && b <= 'Z', '0' <= b && b <= '9':
		return true
	case b == '%', b == '+', b == '-', b == '_', b == '\\':
		return true
	}
	return false
}

func retryableSteamStatus(status int) bool {
	switch status {
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func decodeJSONBody(path string, body []byte, target any) error {
	if len(body) == 0 {
		return nil
	}
	if err := json.Unmarshal(body, target); err != nil {
		return &badResponseError{msg: fmt.Sprintf("decode Steam API %s: %v", path, err), err: err}
	}
	return nil
}

func (c *Client) retryDelay(attempt int) time.Duration {
	if c.retryBackoff != nil {
		return c.retryBackoff(attempt)
	}
	d := time.Duration(300*(1<<uint(attempt-1))) * time.Millisecond
	d += time.Duration(rand.Intn(250)) * time.Millisecond
	return d
}

func pathParts(path string) []string {
	trimmed := strings.Trim(path, "/")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "/")
}

var steamID64Regexp = regexp.MustCompile(`^\d{17}$`)

func successValue(value any) bool {
	switch v := value.(type) {
	case nil:
		return true
	case bool:
		return v
	case float64:
		return v == 1
	case string:
		return v == "1" || strings.EqualFold(v, "true")
	default:
		return false
	}
}

type flexibleFloat float64

func (f *flexibleFloat) UnmarshalJSON(data []byte) error {
	text := strings.TrimSpace(string(data))
	text = strings.Trim(text, `"`)
	if text == "" || text == "null" {
		*f = 0
		return nil
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return err
	}
	*f = flexibleFloat(value)
	return nil
}

type flexibleBool bool

func (b *flexibleBool) UnmarshalJSON(data []byte) error {
	text := strings.TrimSpace(string(data))
	text = strings.Trim(text, `"`)
	switch strings.ToLower(text) {
	case "1", "true":
		*b = true
	case "", "0", "false", "null":
		*b = false
	default:
		value, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return err
		}
		*b = value != 0
	}
	return nil
}

// notAchievableFlag is true only when is_achievable is a clear false: false in any letter case, or a numeric zero,
// bare or quoted. The flag only feeds the unowned-DLC guess, so it never fails the decode: a missing, null, empty or
// unrecognised value stays false and leaves the group marked as achievable. A game's sync must not fail on an odd
// value in this field.
type notAchievableFlag bool

func (n *notAchievableFlag) UnmarshalJSON(data []byte) error {
	text := strings.ToLower(strings.Trim(strings.TrimSpace(string(data)), `"`))
	if text == "false" {
		*n = true
		return nil
	}
	value, err := strconv.ParseFloat(text, 64)
	*n = err == nil && value == 0
	return nil
}

type flexibleInt int64

func (i *flexibleInt) UnmarshalJSON(data []byte) error {
	text := strings.TrimSpace(string(data))
	text = strings.Trim(text, `"`)
	if text == "" || text == "null" {
		*i = 0
		return nil
	}
	value, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return err
	}
	*i = flexibleInt(value)
	return nil
}
