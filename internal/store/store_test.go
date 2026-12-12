package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestSettings(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	if _, err := s.Setting(ctx, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	type cfg struct{ A []string }
	if err := s.SetJSONSetting(ctx, "x", cfg{A: []string{"1", "2"}}); err != nil {
		t.Fatal(err)
	}
	var got cfg
	if err := s.JSONSetting(ctx, "x", &got); err != nil || len(got.A) != 2 {
		t.Fatalf("got %+v err %v", got, err)
	}
}

func row(id string, updated int64, state int) SetRow {
	data, _ := json.Marshal(map[string]any{"id": id, "state": state, "updatedAt": updated})
	return SetRow{GroupID: "g1", Identifier: "A", ID: id, State: state, UpdatedAt: updated, Data: data}
}

func TestUpsertSetsVersioning(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()

	ch, err := s.UpsertSets(ctx, []SetRow{row("preview_1_1_0", 0, 1)})
	if err != nil || len(ch) != 1 {
		t.Fatalf("insert: %v %v", ch, err)
	}
	// Same data again → no change.
	if ch, _ := s.UpsertSets(ctx, []SetRow{row("preview_1_1_0", 0, 1)}); len(ch) != 0 {
		t.Fatalf("unchanged reported as change: %v", ch)
	}
	// Preview → real ID: replaces even though updatedAt is "older" than nothing.
	if ch, _ := s.UpsertSets(ctx, []SetRow{row("100", 50, 6)}); len(ch) != 1 {
		t.Fatal("real ID not stored")
	}
	// Newer version replaces.
	if ch, _ := s.UpsertSets(ctx, []SetRow{row("100", 60, 3)}); len(ch) != 1 {
		t.Fatal("newer version not stored")
	}
	// Stale read (older updatedAt, same ID) is ignored.
	if ch, _ := s.UpsertSets(ctx, []SetRow{row("100", 55, 2)}); len(ch) != 0 {
		t.Fatal("stale version overwrote newer one")
	}
	rows, err := s.GroupSets(ctx, "g1")
	if err != nil || len(rows) != 1 || rows[0].State != 3 || rows[0].ID != "100" {
		t.Fatalf("final rows %+v err %v", rows, err)
	}
}

func TestReopenKeepsData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "re.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.SetSetting(context.Background(), "k", "v")
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v, _ := s.Setting(context.Background(), "k"); v != "v" {
		t.Fatalf("got %q", v)
	}
}

func TestOutboxLifecycle(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	if _, err := s.UpsertSets(ctx, []SetRow{row("100", 10, 1)}); err != nil {
		t.Fatal(err)
	}
	local := row("100", 20, 6)
	it, err := s.Enqueue(ctx, OutboxItem{Kind: "call", GroupID: "g1", Identifier: "A", Payload: json.RawMessage(`{}`),
		ActorSession: "dev", ActorName: "TO", BaseState: 1}, local)
	if err != nil || it.ID == 0 || it.Status != OutboxPending {
		t.Fatalf("enqueue: %+v %v", it, err)
	}
	// Optimistic local state was written with the action.
	if got, _ := s.GetSet(ctx, "g1", "A"); got.State != 6 {
		t.Fatalf("local state %d, want 6", got.State)
	}
	next, err := s.NextPending(ctx)
	if err != nil || next.ID != it.ID {
		t.Fatalf("next: %+v %v", next, err)
	}
	open, _ := s.OpenActionsFor(ctx, "g1", "A")
	if len(open) != 1 {
		t.Fatalf("open actions %d", len(open))
	}
	if err := s.SetOutboxStatus(ctx, it.ID, OutboxDone, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.NextPending(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("still pending: %v", err)
	}
	list, err := s.ListOutbox(ctx, 10)
	if err != nil || len(list) != 1 || list[0].Status != OutboxDone || list[0].DoneAt == nil {
		t.Fatalf("list %+v %v", list, err)
	}
}

func TestSessions(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	if err := s.CreateSession(ctx, Session{IDHash: "h1", UserID: "1", GamerTag: "A", AccessToken: "t", RefreshToken: "r", ExpiresAt: 99}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LatestTOSession(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatal("no TO yet expected")
	}
	_ = s.SetSessionTO(ctx, "h1", true)
	_ = s.UpdateSessionTokens(ctx, "h1", "t2", "r2", 199)
	se, err := s.LatestTOSession(ctx)
	if err != nil || se.AccessToken != "t2" || !se.IsTO || se.ExpiresAt != 199 {
		t.Fatalf("got %+v %v", se, err)
	}
	_ = s.DeleteSession(ctx, "h1")
	if _, err := s.SessionByHash(ctx, "h1"); !errors.Is(err, ErrNotFound) {
		t.Fatal("not deleted")
	}
}

// Points from before named seasons (version 3) move into a season named
// after their ladder.
func TestMigrateLadderPointsToNamedSeasons(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "m.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	old := &Store{db: db}
	if err := old.migrateTo(ctx, 3); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO ladders(id, data) VALUES(7, '{"name":"SF6","mode":"season_events","season":2}')`,
		`INSERT INTO ladder_points VALUES(7, 2, 'tournament/a', 'u1', 'Alpha', 1, 25)`,
		`INSERT INTO ladder_points VALUES(7, 2, 'tournament/a', 'u2', 'Bravo', 2, 20)`,
		`INSERT INTO ladder_finished VALUES(7, 2, 'tournament/a', 100)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	seasons, err := st.LadderSeasons(ctx)
	if err != nil || len(seasons) != 1 || seasons[0].Name != "SF6 season 2" || seasons[0].OldLadder != 7 || seasons[0].OldSeason != 2 {
		t.Fatalf("seasons %+v %v", seasons, err)
	}
	pts, err := st.LadderSeasonPoints(ctx, seasons[0].ID)
	if err != nil || len(pts) != 2 || pts[0].Tag != "Alpha" || pts[0].Points != 25 {
		t.Fatalf("points %+v %v", pts, err)
	}
	if booked, _ := st.LadderEventBooked(ctx, 7, "tournament/a"); booked != seasons[0].ID {
		t.Fatalf("booked %d", booked)
	}
}

func TestPreviewSetsAlwaysTakeNewestRead(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	_, _ = s.UpsertSets(ctx, []SetRow{row("preview_1_1_0", 60, 1)})
	// The bracket was rebuilt (a player joined): the new preview may carry an
	// older updatedAt but is still the truth.
	if ch, _ := s.UpsertSets(ctx, []SetRow{row("preview_1_1_0", 50, 2)}); len(ch) != 1 {
		t.Fatal("rebuilt preview set was ignored as stale")
	}
}

func TestPruneSets(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	mk := func(ident string) SetRow {
		r := row("preview_"+ident, 1, 1)
		r.Identifier = ident
		return r
	}
	_, _ = s.UpsertSets(ctx, []SetRow{mk("A"), mk("B"), mk("C")})
	gone, err := s.PruneSets(ctx, "g1", []string{"A", "C"})
	if err != nil || len(gone) != 1 || gone[0] != "B" {
		t.Fatalf("pruned %v err %v, want [B]", gone, err)
	}
	rows, _ := s.GroupSets(ctx, "g1")
	if len(rows) != 2 {
		t.Fatalf("%d rows left, want 2", len(rows))
	}
}
