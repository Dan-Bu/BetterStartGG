package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// LadderRow is a stored ladder (data is the ladder package's JSON).
type LadderRow struct {
	ID   int64
	Data json.RawMessage
}

// SaveLadder inserts (id 0) or updates a ladder and returns its ID.
func (s *Store) SaveLadder(ctx context.Context, id int64, data json.RawMessage) (int64, error) {
	if id == 0 {
		res, err := s.db.ExecContext(ctx, `INSERT INTO ladders(data) VALUES(?)`, string(data))
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	}
	_, err := s.db.ExecContext(ctx, `UPDATE ladders SET data = ? WHERE id = ?`, string(data), id)
	return id, err
}

// ArchiveLadder hides a ladder; its history stays.
func (s *Store) ArchiveLadder(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE ladders SET archived = 1 WHERE id = ?`, id)
	return err
}

// Ladders lists ladders that are not archived.
func (s *Store) Ladders(ctx context.Context) ([]LadderRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, data FROM ladders WHERE archived = 0 ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LadderRow
	for rows.Next() {
		var r LadderRow
		var data string
		if err := rows.Scan(&r.ID, &data); err != nil {
			return nil, err
		}
		r.Data = json.RawMessage(data)
		out = append(out, r)
	}
	return out, rows.Err()
}

// RatingRow is one player's rating in a ladder, season and scope.
type RatingRow struct {
	LadderID int64
	Season   int
	Scope    string
	UserID   string
	Tag      string
	Rating   float64
	Wins     int
	Losses   int
	LastAt   int64
}

// SaveRating inserts or replaces a rating.
func (s *Store) SaveRating(ctx context.Context, r RatingRow) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO ladder_ratings(ladder_id, season, scope, user_id, tag, rating, wins, losses, last_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(ladder_id, season, scope, user_id) DO UPDATE SET
		   tag = excluded.tag, rating = excluded.rating, wins = excluded.wins,
		   losses = excluded.losses, last_at = excluded.last_at`,
		r.LadderID, r.Season, r.Scope, r.UserID, r.Tag, r.Rating, r.Wins, r.Losses, r.LastAt)
	return err
}

// Ratings returns all ratings of a ladder's season (every scope).
func (s *Store) Ratings(ctx context.Context, ladderID int64, season int) ([]RatingRow, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT ladder_id, season, scope, user_id, tag, rating, wins, losses, last_at
		 FROM ladder_ratings WHERE ladder_id = ? AND season = ?`, ladderID, season)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RatingRow
	for rows.Next() {
		var r RatingRow
		if err := rows.Scan(&r.LadderID, &r.Season, &r.Scope, &r.UserID, &r.Tag, &r.Rating, &r.Wins, &r.Losses, &r.LastAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SaveLadderMatch inserts (id 0) or updates a match and returns its ID.
func (s *Store) SaveLadderMatch(ctx context.Context, id, ladderID int64, state string, data json.RawMessage) (int64, error) {
	if id == 0 {
		res, err := s.db.ExecContext(ctx, `INSERT INTO ladder_matches(ladder_id, state, data) VALUES(?, ?, ?)`,
			ladderID, state, string(data))
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	}
	_, err := s.db.ExecContext(ctx, `UPDATE ladder_matches SET state = ?, data = ? WHERE id = ?`, state, string(data), id)
	return id, err
}

// LadderMatches returns matches in the given states, newest first.
func (s *Store) LadderMatches(ctx context.Context, states []string, limit int) ([]json.RawMessage, error) {
	if len(states) == 0 {
		return nil, nil
	}
	q := `SELECT data FROM ladder_matches WHERE state IN (?` + strings.Repeat(",?", len(states)-1) + `) ORDER BY id DESC LIMIT ?`
	args := make([]any, 0, len(states)+1)
	for _, st := range states {
		args = append(args, st)
	}
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []json.RawMessage
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		out = append(out, json.RawMessage(data))
	}
	return out, rows.Err()
}

// PointsRow is the points one player got for one ladder event.
type PointsRow struct {
	UserID string
	Tag    string
	Place  int
	Points int
}

// LadderSeason is a named season that ladder events are booked into.
type LadderSeason struct {
	ID        int64
	Name      string
	CreatedAt int64
	OldLadder int64 // set for seasons made from an earlier version's numbered season
	OldSeason int
}

// CreateLadderSeason adds a season.
func (s *Store) CreateLadderSeason(ctx context.Context, name string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO ladder_seasons(name, created_at) VALUES(?, ?)`, name, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// LadderSeasons lists seasons that are not archived, oldest first.
func (s *Store) LadderSeasons(ctx context.Context) ([]LadderSeason, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, created_at, COALESCE(old_ladder, 0), COALESCE(old_season, 0)
		 FROM ladder_seasons WHERE archived = 0 ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LadderSeason
	for rows.Next() {
		var x LadderSeason
		if err := rows.Scan(&x.ID, &x.Name, &x.CreatedAt, &x.OldLadder, &x.OldSeason); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// BookEventPoints stores the points of one ladder event in a season. A ladder
// event counts for one season only: booking it again replaces its points,
// also when it moves to another season.
func (s *Store) BookEventPoints(ctx context.Context, seasonID, ladderID int64, scope string, rows []PointsRow) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM ladder_event_points WHERE ladder_id = ? AND scope = ?`, ladderID, scope); err != nil {
		return err
	}
	for _, r := range rows {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO ladder_event_points(season_id, ladder_id, scope, user_id, tag, place, points) VALUES(?, ?, ?, ?, ?, ?, ?)`,
			seasonID, ladderID, scope, r.UserID, r.Tag, r.Place, r.Points); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO ladder_events_booked(ladder_id, scope, season_id, finished_at) VALUES(?, ?, ?, ?)
		 ON CONFLICT(ladder_id, scope) DO UPDATE SET season_id = excluded.season_id, finished_at = excluded.finished_at`,
		ladderID, scope, seasonID, time.Now().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

// SeasonPoints is a player's points over a season.
type SeasonPoints struct {
	UserID string
	Tag    string
	Points int
	Events int
	Best   int // best place
}

// LadderSeasonPoints sums the points booked into a season, best first.
func (s *Store) LadderSeasonPoints(ctx context.Context, seasonID int64) ([]SeasonPoints, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT user_id, MAX(tag), SUM(points), COUNT(*), MIN(place) FROM ladder_event_points
		 WHERE season_id = ? GROUP BY user_id
		 ORDER BY SUM(points) DESC, MIN(place) ASC, MAX(tag) ASC`, seasonID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SeasonPoints
	for rows.Next() {
		var p SeasonPoints
		if err := rows.Scan(&p.UserID, &p.Tag, &p.Points, &p.Events, &p.Best); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// LadderEventBooked returns the season a ladder event's points went to (0 = not yet).
func (s *Store) LadderEventBooked(ctx context.Context, ladderID int64, scope string) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx,
		`SELECT season_id FROM ladder_events_booked WHERE ladder_id = ? AND scope = ?`, ladderID, scope).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// LadderSeasonEvents counts the ladder events booked into each season.
func (s *Store) LadderSeasonEvents(ctx context.Context) (map[int64]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT season_id, COUNT(*) FROM ladder_events_booked GROUP BY season_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// LadderMatch returns one match, or ErrNotFound.
func (s *Store) LadderMatch(ctx context.Context, id int64) (json.RawMessage, error) {
	var data string
	err := s.db.QueryRowContext(ctx, `SELECT data FROM ladder_matches WHERE id = ?`, id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return json.RawMessage(data), err
}

// LadderMatchesOf returns a ladder's matches in the given state, oldest first.
func (s *Store) LadderMatchesOf(ctx context.Context, ladderID int64, state string) ([]json.RawMessage, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT data FROM ladder_matches WHERE ladder_id = ? AND state = ? ORDER BY id`, ladderID, state)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []json.RawMessage
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		out = append(out, json.RawMessage(data))
	}
	return out, rows.Err()
}

// ReplaceRatings swaps all ratings of one ladder event (or season) for rows.
func (s *Store) ReplaceRatings(ctx context.Context, ladderID int64, season int, scope string, rows []RatingRow) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM ladder_ratings WHERE ladder_id = ? AND season = ? AND scope = ?`,
		ladderID, season, scope); err != nil {
		return err
	}
	for _, r := range rows {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO ladder_ratings(ladder_id, season, scope, user_id, tag, rating, wins, losses, last_at)
			 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			ladderID, season, scope, r.UserID, r.Tag, r.Rating, r.Wins, r.Losses, r.LastAt); err != nil {
			return err
		}
	}
	return tx.Commit()
}
