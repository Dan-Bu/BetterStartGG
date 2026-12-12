// Package store keeps Callout's state in a single SQLite file in the
// data folder: settings, the cached tournament structure and every set of the
// watched bracket groups. It lets the app restart (or run offline) without
// losing what it knew.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	_ "modernc.org/sqlite" // pure-Go SQLite driver (no cgo → easy cross-compile)
)

// Store wraps the SQLite database.
type Store struct {
	db *sql.DB
}

// Open opens (or creates) the database at path and applies migrations.
func Open(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// SQLite allows one writer; a single connection avoids SQLITE_BUSY churn.
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(context.Background()); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

var migrations = []string{
	// 1: initial schema
	`CREATE TABLE settings (
		key   TEXT PRIMARY KEY,
		value TEXT NOT NULL
	);
	CREATE TABLE sets (
		group_id   TEXT    NOT NULL,
		identifier TEXT    NOT NULL, -- stable across preview → real ID switch
		id         TEXT    NOT NULL, -- current start.gg set ID (may be preview_…)
		state      INTEGER NOT NULL,
		updated_at INTEGER NOT NULL, -- start.gg Set.updatedAt, used as version
		data       TEXT    NOT NULL, -- JSON of startgg.SetFields
		PRIMARY KEY (group_id, identifier)
	);
	CREATE INDEX sets_id ON sets(id);`,
	// 2: login sessions, outbox of start.gg actions, audit log
	`CREATE TABLE sessions (
		id_hash       TEXT PRIMARY KEY, -- sha256 of the cookie value
		user_id       TEXT    NOT NULL,
		gamer_tag     TEXT    NOT NULL,
		scopes        TEXT    NOT NULL,
		access_token  TEXT    NOT NULL,
		refresh_token TEXT    NOT NULL,
		expires_at    INTEGER NOT NULL,
		is_to         INTEGER NOT NULL DEFAULT 0,
		device        TEXT    NOT NULL DEFAULT '',
		created_at    INTEGER NOT NULL,
		last_seen     INTEGER NOT NULL
	);
	CREATE TABLE outbox (
		id            INTEGER PRIMARY KEY AUTOINCREMENT,
		created_at    INTEGER NOT NULL,
		kind          TEXT    NOT NULL,
		group_id      TEXT    NOT NULL,
		identifier    TEXT    NOT NULL,
		payload       TEXT    NOT NULL,
		actor_session TEXT    NOT NULL,
		actor_name    TEXT    NOT NULL,
		base_state    INTEGER NOT NULL,
		base_winner   INTEGER,
		status        TEXT    NOT NULL,
		attempts      INTEGER NOT NULL DEFAULT 0,
		last_error    TEXT    NOT NULL DEFAULT '',
		done_at       INTEGER
	);
	CREATE INDEX outbox_status ON outbox(status, id);
	CREATE INDEX outbox_set ON outbox(group_id, identifier);
	CREATE TABLE audit (
		id     INTEGER PRIMARY KEY AUTOINCREMENT,
		at     INTEGER NOT NULL,
		actor  TEXT    NOT NULL,
		device TEXT    NOT NULL,
		action TEXT    NOT NULL,
		detail TEXT    NOT NULL
	);`,
	// 3: ladder (local matchmaking with Elo)
	`CREATE TABLE ladders (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		archived   INTEGER NOT NULL DEFAULT 0,
		data       TEXT    NOT NULL -- JSON of ladder.Ladder
	);
	CREATE TABLE ladder_ratings (
		ladder_id INTEGER NOT NULL,
		season    INTEGER NOT NULL,
		scope     TEXT    NOT NULL, -- '' (whole season) or the tournament
		user_id   TEXT    NOT NULL,
		tag       TEXT    NOT NULL,
		rating    REAL    NOT NULL,
		wins      INTEGER NOT NULL,
		losses    INTEGER NOT NULL,
		last_at   INTEGER NOT NULL,
		PRIMARY KEY (ladder_id, season, scope, user_id)
	);
	CREATE TABLE ladder_matches (
		id        INTEGER PRIMARY KEY AUTOINCREMENT,
		ladder_id INTEGER NOT NULL,
		state     TEXT    NOT NULL,
		data      TEXT    NOT NULL -- JSON of ladder.Match
	);
	CREATE INDEX ladder_matches_state ON ladder_matches(state);
	CREATE INDEX ladder_matches_ladder ON ladder_matches(ladder_id, id);
	CREATE TABLE ladder_points (
		ladder_id INTEGER NOT NULL,
		season    INTEGER NOT NULL,
		scope     TEXT    NOT NULL,
		user_id   TEXT    NOT NULL,
		tag       TEXT    NOT NULL,
		place     INTEGER NOT NULL,
		points    INTEGER NOT NULL,
		PRIMARY KEY (ladder_id, season, scope, user_id)
	);
	CREATE TABLE ladder_finished (
		ladder_id   INTEGER NOT NULL,
		season      INTEGER NOT NULL,
		scope       TEXT    NOT NULL,
		finished_at INTEGER NOT NULL,
		PRIMARY KEY (ladder_id, season, scope)
	);`,
	// 4: named seasons for season_events ladders. Each ladder event is booked
	// into one season; points of earlier versions move into a season named
	// after their ladder.
	`CREATE TABLE ladder_seasons (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		name       TEXT    NOT NULL,
		created_at INTEGER NOT NULL,
		archived   INTEGER NOT NULL DEFAULT 0,
		old_ladder INTEGER, -- migrated from (ladder, season number)
		old_season INTEGER
	);
	INSERT INTO ladder_seasons(name, created_at, old_ladder, old_season)
		SELECT COALESCE(json_extract(l.data, '$.name'), 'Ladder') || ' season ' || p.season, CAST(strftime('%s', 'now') AS INTEGER),
		       p.ladder_id, p.season
		FROM (SELECT ladder_id, season FROM ladder_points UNION SELECT ladder_id, season FROM ladder_finished) p
		LEFT JOIN ladders l ON l.id = p.ladder_id;
	CREATE TABLE ladder_event_points (
		season_id INTEGER NOT NULL,
		ladder_id INTEGER NOT NULL,
		scope     TEXT    NOT NULL,
		user_id   TEXT    NOT NULL,
		tag       TEXT    NOT NULL,
		place     INTEGER NOT NULL,
		points    INTEGER NOT NULL,
		PRIMARY KEY (season_id, ladder_id, scope, user_id)
	);
	INSERT INTO ladder_event_points
		SELECT s.id, p.ladder_id, p.scope, p.user_id, p.tag, p.place, p.points
		FROM ladder_points p JOIN ladder_seasons s ON s.old_ladder = p.ladder_id AND s.old_season = p.season;
	CREATE TABLE ladder_events_booked (
		ladder_id   INTEGER NOT NULL,
		scope       TEXT    NOT NULL,
		season_id   INTEGER NOT NULL,
		finished_at INTEGER NOT NULL,
		PRIMARY KEY (ladder_id, scope) -- one ladder event counts for one season
	);
	INSERT OR REPLACE INTO ladder_events_booked
		SELECT f.ladder_id, f.scope, s.id, f.finished_at
		FROM ladder_finished f JOIN ladder_seasons s ON s.old_ladder = f.ladder_id AND s.old_season = f.season;
	DROP TABLE ladder_points;
	DROP TABLE ladder_finished;`,
	// 5: bracket results reported by a player, waiting for the opponent or a TO.
	`CREATE TABLE set_claims (
		group_id    TEXT    NOT NULL,
		identifier  TEXT    NOT NULL,
		user_id     TEXT    NOT NULL, -- start.gg user who reported
		entrant_id  TEXT    NOT NULL, -- their entrant in the set
		tag         TEXT    NOT NULL,
		report      TEXT    NOT NULL, -- JSON: winner and scores
		state       TEXT    NOT NULL, -- pending | disputed
		disputed_by TEXT    NOT NULL DEFAULT '',
		created_at  INTEGER NOT NULL,
		PRIMARY KEY (group_id, identifier)
	);`,
}

func (s *Store) migrate(ctx context.Context) error { return s.migrateTo(ctx, len(migrations)) }

// migrateTo applies migrations up to version target (tests stop early).
func (s *Store) migrateTo(ctx context.Context, target int) error {
	var version int
	if err := s.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	for i := version; i < target; i++ {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// ErrNotFound is returned when a requested row does not exist.
var ErrNotFound = errors.New("not found")

// Setting returns a setting value, or ErrNotFound.
func (s *Store) Setting(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return v, err
}

// SetSetting stores a setting value.
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO settings(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// JSONSetting decodes a JSON setting into v. Returns ErrNotFound if unset.
func (s *Store) JSONSetting(ctx context.Context, key string, v any) error {
	raw, err := s.Setting(ctx, key)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(raw), v)
}

// SetJSONSetting stores v as JSON.
func (s *Store) SetJSONSetting(ctx context.Context, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.SetSetting(ctx, key, string(b))
}

// SetRow is one stored set.
type SetRow struct {
	GroupID    string
	Identifier string
	ID         string
	State      int
	UpdatedAt  int64
	Data       json.RawMessage
}

// UpsertSets stores sets of one group and returns the rows that changed.
//
// start.gg reads can lag behind writes by up to a minute, so a row is only
// replaced when the incoming version (UpdatedAt) is not older than the stored
// one, or when the set ID changed (preview → real ID). Identical data is
// skipped so callers only broadcast real changes.
func (s *Store) UpsertSets(ctx context.Context, rows []SetRow) ([]SetRow, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var changed []SetRow
	for _, r := range rows {
		var oldID, oldData string
		var oldUpdated int64
		err := tx.QueryRowContext(ctx,
			`SELECT id, updated_at, data FROM sets WHERE group_id = ? AND identifier = ?`,
			r.GroupID, r.Identifier).Scan(&oldID, &oldUpdated, &oldData)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			// new
		case err != nil:
			return nil, err
		case oldData == string(r.Data):
			continue // unchanged
		case r.UpdatedAt < oldUpdated && oldID == r.ID && !strings.HasPrefix(r.ID, "preview_"):
			// Stale read: we already have a newer version. Preview sets
			// (group not started) are generated on the fly, so the newest
			// read always wins there: the bracket may have changed shape.
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO sets(group_id, identifier, id, state, updated_at, data) VALUES(?, ?, ?, ?, ?, ?)
			 ON CONFLICT(group_id, identifier) DO UPDATE SET
			   id = excluded.id, state = excluded.state, updated_at = excluded.updated_at, data = excluded.data`,
			r.GroupID, r.Identifier, r.ID, r.State, r.UpdatedAt, string(r.Data)); err != nil {
			return nil, err
		}
		changed = append(changed, r)
	}
	return changed, tx.Commit()
}

// PruneSets deletes the stored sets of a group whose identifiers are not in
// keep (start.gg no longer has them: the bracket changed shape, e.g. a player
// joined) and that have no open outbox actions. Returns the removed
// identifiers.
func (s *Store) PruneSets(ctx context.Context, groupID string, keep []string) ([]string, error) {
	want := make(map[string]bool, len(keep))
	for _, k := range keep {
		want[k] = true
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT identifier FROM sets WHERE group_id = ? AND identifier NOT IN (
		   SELECT identifier FROM outbox WHERE group_id = ? AND status IN (?, ?, ?))`,
		groupID, groupID, OutboxPending, OutboxConflict, OutboxFailed)
	if err != nil {
		return nil, err
	}
	var gone []string
	for rows.Next() {
		var ident string
		if err := rows.Scan(&ident); err != nil {
			rows.Close()
			return nil, err
		}
		if !want[ident] {
			gone = append(gone, ident)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, ident := range gone {
		if _, err := s.db.ExecContext(ctx,
			`DELETE FROM sets WHERE group_id = ? AND identifier = ?`, groupID, ident); err != nil {
			return nil, err
		}
	}
	return gone, nil
}

// GroupSets returns all stored sets of a phase group.
func (s *Store) GroupSets(ctx context.Context, groupID string) ([]SetRow, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT group_id, identifier, id, state, updated_at, data FROM sets WHERE group_id = ? ORDER BY identifier`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SetRow
	for rows.Next() {
		var r SetRow
		var data string
		if err := rows.Scan(&r.GroupID, &r.Identifier, &r.ID, &r.State, &r.UpdatedAt, &data); err != nil {
			return nil, err
		}
		r.Data = json.RawMessage(data)
		out = append(out, r)
	}
	return out, rows.Err()
}
