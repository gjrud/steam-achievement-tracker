package repository

import (
	"database/sql"
	"strings"
)

func pruneProfileAchievements(tx *sql.Tx, profileID, appID int64, achievements []AchievementRecord) error {
	if len(achievements) == 0 {
		if _, err := tx.Exec(`delete from profile_achievements where profile_id=? and appid=?`, profileID, appID); err != nil {
			return err
		}
		_, err := tx.Exec(`delete from achievements where appid=? and not exists (select 1 from profile_achievements pa where pa.appid=achievements.appid and pa.apiname=achievements.apiname)`, appID)
		return err
	}
	pl := make([]string, len(achievements))
	args := make([]any, 0, len(achievements)+2)
	args = append(args, profileID, appID)
	for i, ach := range achievements {
		pl[i] = "?"
		args = append(args, ach.APIName)
	}
	if _, err := tx.Exec(`delete from profile_achievements where profile_id=? and appid=? and apiname not in (`+strings.Join(pl, ",")+")", args...); err != nil {
		return err
	}
	args = make([]any, 0, len(achievements)+1)
	args = append(args, appID)
	for _, ach := range achievements {
		args = append(args, ach.APIName)
	}
	_, err := tx.Exec(`delete from achievements where appid=? and apiname not in (`+strings.Join(pl, ",")+`) and not exists (select 1 from profile_achievements pa where pa.appid=achievements.appid and pa.apiname=achievements.apiname)`, args...)
	return err
}

// Orphan-delete statements for deleteOrphanRowsForAppIDs. Each takes one bound JSON array of app ids (int64sJSON) as
// its only argument. They are package-level so the query-plan tests run the shipped SQL.
const (
	deleteOrphanAchievementsSQL = `delete from achievements where appid in (select value from json_each(?)) and not exists (
		select 1 from profile_achievements pa where pa.appid=achievements.appid and pa.apiname=achievements.apiname
	)`
	deleteOrphanGameSetsSQL = `delete from game_sets where appid in (select value from json_each(?)) and not exists (select 1 from profile_games pg where pg.appid=game_sets.appid)`
	deleteOrphanGamesSQL    = `delete from games where appid in (select value from json_each(?)) and not exists (select 1 from profile_games pg where pg.appid=games.appid)
		and not exists (select 1 from profile_achievements pa where pa.appid=games.appid)
		and not exists (select 1 from profile_unowned_dlc_sets u where u.appid=games.appid)
		and not exists (select 1 from profile_game_flags f where f.appid=games.appid)
		and not exists (select 1 from profile_owned_games po where po.appid=games.appid)
		and not exists (select 1 from profile_game_tags t where t.appid=games.appid)
		and not exists (select 1 from game_snapshots s where s.appid=games.appid)`
)

func deleteOrphanRowsForAppIDs(tx *sql.Tx, appIDs []int64) error {
	if len(appIDs) == 0 {
		return nil
	}
	idsJSON, err := int64sJSON(appIDs)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(deleteOrphanAchievementsSQL, idsJSON); err != nil {
		return err
	}
	if _, err := tx.Exec(deleteOrphanGameSetsSQL, idsJSON); err != nil {
		return err
	}
	_, err = tx.Exec(deleteOrphanGamesSQL, idsJSON)
	return err
}

// orphanCoverRowsSQL selects the cover rows, among one bound JSON array of image app ids, that no entry displays. It is
// the orphan test of deleteOrphanCoverRows, split like entriesForImageAppSQL so it uses the indexes. A row is kept
// when some entry has app id = image id (idx_profile_games_appid), or when some entry is bound to it as DLC
// (idx_game_sets_dlcappid, then the entry via idx_profile_games_appid). Together the two NOT EXISTS cover every entry
// that displays the image. Unowned DLC sets (profile_unowned_dlc_sets, not entries) display the same covers: a row is
// also kept when an unowned set is bound to it as DLC (idx_profile_unowned_dlc_sets_dlcappid), or when an unowned set
// of the app falls back to it (idx_profile_unowned_dlc_sets_appid). Package-level so the query-plan tests run the shipped SQL.
const orphanCoverRowsSQL = `select image_appid from cover_images where image_appid in (select value from json_each(?))
	and not exists (select 1 from profile_games pg where pg.appid = cover_images.image_appid)
	and not exists (select 1 from game_sets gs
		join profile_games pg on pg.appid=gs.appid and pg.groupid=gs.groupid
		where gs.dlcappid = cover_images.image_appid and gs.dlcappid <> 0)
	and not exists (select 1 from profile_unowned_dlc_sets u where u.dlcappid = cover_images.image_appid)
	and not exists (select 1 from profile_unowned_dlc_sets u where u.appid = cover_images.image_appid)
	order by image_appid`

// deleteOrphanCoverRows removes cached cover rows for the given image app ids that no remaining entry displays.
// A game's cover also stays while any entry of that game remains, since its DLC entries fall back to it.
// It returns the image app ids whose rows were actually deleted; only those have cached files to remove.
func deleteOrphanCoverRows(tx *sql.Tx, imageAppIDs []int64) ([]int64, error) {
	if len(imageAppIDs) == 0 {
		return nil, nil
	}
	idsJSON, err := int64sJSON(imageAppIDs)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(orphanCoverRowsSQL, idsJSON)
	if err != nil {
		return nil, err
	}
	var orphans []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		orphans = append(orphans, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for _, id := range orphans {
		if _, err := tx.Exec(`delete from cover_images where image_appid=?`, id); err != nil {
			return nil, err
		}
	}
	return orphans, nil
}
