package ladder

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/Dan-Bu/BetterStartGG/internal/store"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time        { return c.t }
func (c *clock) add(d time.Duration)   { c.t = c.t.Add(d) }
func boolp(b bool) *bool               { return &b }
func intp(i int) *int                  { return &i }
func who(id string) Who                { return Who{UserID: id, Tag: "P" + id} }
func (s *Service) open() []*Match      { return s.State().Matches }
func (s *Service) queued(id int64) int { return len(s.State().Ladders[s.idx(id)].Queue) }
func (s *Service) idx(id int64) int {
	for i, l := range s.State().Ladders {
		if l.ID == id {
			return i
		}
	}
	return -1
}

type fixture struct {
	t     *testing.T
	st    *store.Store
	clk   *clock
	event string
	s     *Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "l.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := &fixture{t: t, st: st, clk: &clock{time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC)}, event: "tournament/weekly-1"}
	f.s = f.reload()
	return f
}

// reload simulates a restart on the same database.
func (f *fixture) reload() *Service {
	f.t.Helper()
	s, err := New(context.Background(), f.st, nil, Options{
		Now:   f.clk.now,
		Event: func() (string, string) { return f.event, f.event },
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

func (f *fixture) ladder(mode Mode) int64 {
	f.t.Helper()
	l, err := f.s.CreateLadder(context.Background(), LadderInput{Name: "SF6", Game: "Street Fighter 6", Mode: mode, Open: boolp(true)})
	if err != nil {
		f.t.Fatal(err)
	}
	return l.ID
}

// play queues a and b, accepts, a reports a 3-x win, b confirms.
func (f *fixture) play(ladder int64, winner, loser string) *Match {
	f.t.Helper()
	ctx := context.Background()
	must(f.t, f.s.Join(ctx, who(winner), ladder))
	must(f.t, f.s.Join(ctx, who(loser), ladder))
	if len(f.s.open()) == 0 { // rematch: waits a bit
		f.clk.add(rematchAfter)
		f.s.Touch(winner)
		f.s.Touch(loser)
		f.s.Tick(ctx)
	}
	ms := f.s.open()
	if len(ms) != 1 || ms[0].State != StateAccept {
		f.t.Fatalf("expected one offer, got %+v", ms)
	}
	m := ms[0]
	must(f.t, f.s.Accept(ctx, winner, m.ID, true))
	must(f.t, f.s.Accept(ctx, loser, m.ID, true))
	must(f.t, f.s.Report(ctx, winner, m.ID, 3, 1))
	must(f.t, f.s.Confirm(ctx, loser, m.ID, true))
	return f.s.State().Recent[0]
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestEloDelta(t *testing.T) {
	if d := EloDelta(1500, 1500); d != 16 {
		t.Fatalf("even match: %v", d)
	}
	if up, down := EloDelta(1300, 1700), EloDelta(1700, 1300); up <= 16 || down >= 16 || up+down != 32 {
		t.Fatalf("upset %v, expected win %v", up, down)
	}
}

func TestValidScore(t *testing.T) {
	for _, c := range []struct {
		bo, a, b int
		ok       bool
	}{{5, 3, 0, true}, {5, 2, 3, true}, {5, 3, 3, false}, {5, 2, 1, false}, {5, 4, 1, false}, {1, 1, 0, true}, {3, 2, -1, false}} {
		if err := validScore(c.bo, c.a, c.b); (err == nil) != c.ok {
			t.Errorf("bo%d %d-%d: %v", c.bo, c.a, c.b, err)
		}
	}
}

func TestQueueMatchReportConfirm(t *testing.T) {
	f := newFixture(t)
	id := f.ladder(ModeSeason)
	m := f.play(id, "1", "2")
	if m.State != StateDone || m.Winner != 0 || m.Score != [2]int{3, 1} || m.Delta != 16 {
		t.Fatalf("match %+v", m)
	}
	st := f.s.State().Ladders[0].Standings
	if len(st) != 2 || st[0].UserID != "1" || st[0].Rating != 1516 || st[1].Rating != 1484 || st[0].Wins != 1 || st[1].Losses != 1 {
		t.Fatalf("standings %+v", st)
	}
	// Ratings survive a restart.
	if st := f.reload().State().Ladders[0].Standings; len(st) != 2 || st[0].Rating != 1516 {
		t.Fatalf("after restart %+v", st)
	}
}

func TestCannotQueueWithOpenMatch(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	id := f.ladder(ModeSeason)
	must(t, f.s.Join(ctx, who("1"), id))
	must(t, f.s.Join(ctx, who("2"), id))
	m := f.s.open()[0]
	if err := f.s.Join(ctx, who("1"), id); !errors.Is(err, ErrInvalid) {
		t.Fatalf("queue during offer: %v", err)
	}
	must(t, f.s.Accept(ctx, "1", m.ID, true))
	must(t, f.s.Accept(ctx, "2", m.ID, true))
	must(t, f.s.Report(ctx, "1", m.ID, 3, 2))
	// The reporter may queue again; the opponent has to confirm first.
	must(t, f.s.Join(ctx, who("1"), id))
	if err := f.s.Join(ctx, who("2"), id); !errors.Is(err, ErrInvalid) {
		t.Fatalf("queue before confirming: %v", err)
	}
	if err := f.s.Report(ctx, "3", m.ID, 3, 0); !errors.Is(err, ErrInvalid) && !errors.Is(err, ErrNotFound) {
		t.Fatalf("stranger reported: %v", err)
	}
}

func TestAcceptTimeoutRequeuesAccepter(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	id := f.ladder(ModeSeason)
	must(t, f.s.Join(ctx, who("1"), id))
	f.clk.add(10 * time.Second)
	must(t, f.s.Join(ctx, who("2"), id))
	m := f.s.open()[0]
	must(t, f.s.Accept(ctx, "2", m.ID, true))
	f.clk.add(AcceptWindow)
	f.s.Touch("2")
	f.s.Tick(ctx)
	if len(f.s.open()) != 0 {
		t.Fatal("offer still open")
	}
	q := f.s.State().Ladders[0].Queue
	if len(q) != 1 || q[0].UserID != "2" {
		t.Fatalf("queue %+v", q)
	}
	if r := f.s.State().Recent[0]; r.State != StateCancelled || r.Note != "no answer from P1" {
		t.Fatalf("recent %+v", r)
	}
}

func TestDeclineAndPresence(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	id := f.ladder(ModeSeason)
	must(t, f.s.Join(ctx, who("1"), id))
	must(t, f.s.Join(ctx, who("2"), id))
	m := f.s.open()[0]
	must(t, f.s.Accept(ctx, "1", m.ID, true))
	must(t, f.s.Accept(ctx, "2", m.ID, false))
	if f.s.queued(id) != 1 {
		t.Fatalf("accepter should be back in the queue")
	}
	// Player 1's phone goes quiet: out of the queue after the timeout.
	f.clk.add(PresenceTimeout + time.Second)
	f.s.Tick(ctx)
	if f.s.queued(id) != 0 {
		t.Fatal("silent player still queued")
	}
}

func TestConfirmTimeoutAndDispute(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	id := f.ladder(ModeSeason)
	start := func(a, b string) *Match {
		must(t, f.s.Join(ctx, who(a), id))
		must(t, f.s.Join(ctx, who(b), id))
		if len(f.s.open()) == 0 {
			// Same two players again: the rematch waits until both waited a while.
			f.clk.add(rematchAfter)
			f.s.Touch(a)
			f.s.Touch(b)
			f.s.Tick(ctx)
		}
		m := f.s.open()[0]
		must(t, f.s.Accept(ctx, a, m.ID, true))
		must(t, f.s.Accept(ctx, b, m.ID, true))
		return m
	}
	m := start("1", "2")
	must(t, f.s.Report(ctx, "2", m.ID, 3, 0))
	f.clk.add(ConfirmWindow)
	f.s.Touch("1")
	f.s.Touch("2")
	f.s.Tick(ctx)
	if r := f.s.State().Recent[0]; r.State != StateDone || r.Winner != 1 || r.Note != "confirmed automatically" {
		t.Fatalf("auto confirm %+v", r)
	}

	m = start("1", "2")
	must(t, f.s.Report(ctx, "1", m.ID, 3, 0))
	must(t, f.s.Confirm(ctx, "2", m.ID, false))
	if got := f.s.open()[0]; got.State != StateDisputed {
		t.Fatalf("dispute %+v", got)
	}
	must(t, f.s.Resolve(ctx, m.ID, &[2]int{1, 3}, "TO"))
	if r := f.s.State().Recent[0]; r.State != StateDone || r.Winner != 1 || r.Score != [2]int{1, 3} {
		t.Fatalf("resolved %+v", r)
	}
}

func TestMatchmakingPrefersCloseRatingsAndWidens(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	id := f.ladder(ModeSeason)
	l := f.s.ladders[id]
	set := func(user string, r float64) {
		f.s.ratings[ratingKey{id, l.Season, "", user}] = &store.RatingRow{LadderID: id, Season: 1, UserID: user, Tag: "P" + user, Rating: r, Wins: 1}
	}
	set("a", 1500)
	set("b", 1900)
	set("c", 1540)
	must(t, f.s.Join(ctx, who("a"), id))
	must(t, f.s.Join(ctx, who("b"), id))
	if len(f.s.open()) != 0 {
		t.Fatal("400 apart matched right away")
	}
	must(t, f.s.Join(ctx, who("c"), id))
	ms := f.s.open()
	if len(ms) != 1 || ms[0].Players[0].UserID != "a" || ms[0].Players[1].UserID != "c" {
		t.Fatalf("expected a vs c: %+v", ms)
	}
	// b alone; d far away joins; after waiting, the gap widens enough.
	set("d", 1200)
	must(t, f.s.Join(ctx, who("d"), id))
	if len(f.s.open()) != 1 {
		t.Fatal("700 apart matched right away")
	}
	f.clk.add(45 * time.Second)
	f.s.Touch("b")
	f.s.Touch("d")
	f.s.Tick(ctx)
	found := false
	for _, m := range f.s.open() {
		found = found || (m.Players[0].UserID == "b" && m.Players[1].UserID == "d")
	}
	if !found {
		t.Fatalf("long wait should widen the gap: %+v", f.s.open())
	}
}

func TestSeasonEventsPoints(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// A season_events ladder needs a season.
	if _, err := f.s.CreateLadder(ctx, LadderInput{Name: "SF6", Mode: ModeSeasonEvents}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ladder without season: %v", err)
	}
	winter, err := f.s.CreateSeason(ctx, "Winter 2026")
	must(t, err)
	if _, err := f.s.CreateSeason(ctx, " winter 2026 "); !errors.Is(err, ErrInvalid) {
		t.Fatalf("duplicate season name: %v", err)
	}
	l, err := f.s.CreateLadder(ctx, LadderInput{Name: "SF6", Mode: ModeSeasonEvents, SeasonID: &winter.ID, Open: boolp(true)})
	must(t, err)
	id := l.ID

	f.play(id, "1", "2")
	f.clk.add(time.Minute)
	f.play(id, "1", "3")
	rows, err := f.s.FinishEvent(ctx, id, "")
	must(t, err)
	if len(rows) != 3 || rows[0].UserID != "1" || rows[0].Points != 20 || rows[1].Points != 16 {
		t.Fatalf("points %+v", rows)
	}
	v := f.s.State().Ladders[0]
	if !v.EventFinished || v.BookedSeason != winter.ID || v.SeasonName != "Winter 2026" || len(v.SeasonPoints) != 3 || v.SeasonPoints[0].Points != 20 {
		t.Fatalf("view %+v", v)
	}

	// Next event: fresh ratings, points add up in the same season.
	f.event = "tournament/weekly-2"
	if st := f.s.State().Ladders[0]; len(st.Standings) != 0 || st.EventFinished {
		t.Fatalf("new event should start empty: %+v", st)
	}
	f.clk.add(time.Minute)
	f.play(id, "2", "1")
	_, err = f.s.FinishEvent(ctx, id, "")
	must(t, err)
	sp := f.s.State().Ladders[0].SeasonPoints
	// Event 1: P1 1st (20), P3 2nd on rating (lost to a stronger P1: 16), P2 3rd (13).
	// Event 2: P2 1st (20), P1 2nd (16). Totals: P1 36, P2 33, P3 16.
	if len(sp) != 3 || sp[0].UserID != "1" || sp[0].Points != 36 || sp[1].Points != 33 || sp[2].Points != 16 || sp[0].Events != 2 {
		t.Fatalf("season points %+v", sp)
	}
	if ss := f.s.State().Seasons; len(ss) != 1 || ss[0].Events != 2 {
		t.Fatalf("seasons %+v", ss)
	}

	// Book event 2 into another season instead: it moves, nothing counts twice.
	spring, err := f.s.CreateSeason(ctx, "Spring 2027")
	must(t, err)
	_, err = f.s.UpdateLadder(ctx, id, LadderInput{Name: "SF6", Mode: ModeSeasonEvents, SeasonID: &spring.ID})
	must(t, err)
	_, err = f.s.FinishEvent(ctx, id, "")
	must(t, err)
	st := f.s.State()
	if sp := st.Ladders[0].SeasonPoints; len(sp) != 2 || sp[0].UserID != "2" || sp[0].Points != 20 {
		t.Fatalf("spring %+v", sp)
	}
	pts, err := f.st.LadderSeasonPoints(ctx, winter.ID)
	must(t, err)
	if len(pts) != 3 || pts[0].Points != 20 || pts[0].Events != 1 {
		t.Fatalf("winter after the move %+v", pts)
	}
	if st.Seasons[0].ID != spring.ID || st.Seasons[0].Events != 1 || st.Seasons[1].Events != 1 {
		t.Fatalf("season counts %+v", st.Seasons)
	}

	if _, err := f.s.EndSeason(ctx, id); !errors.Is(err, ErrInvalid) {
		t.Fatalf("named seasons are switched, not ended: %v", err)
	}
	// Seasons survive a restart.
	if ss := f.reload().State().Seasons; len(ss) != 2 {
		t.Fatalf("after restart %+v", ss)
	}
}

func TestEventModeResetsPerEvent(t *testing.T) {
	f := newFixture(t)
	id := f.ladder(ModeEvent)
	f.play(id, "1", "2")
	if len(f.s.State().Ladders[0].Standings) != 2 {
		t.Fatal("no standings")
	}
	f.event = "tournament/weekly-2"
	if len(f.s.State().Ladders[0].Standings) != 0 {
		t.Fatal("event mode must start over")
	}
	if _, err := f.s.EndSeason(context.Background(), id); !errors.Is(err, ErrInvalid) {
		t.Fatalf("event ladders have no seasons: %v", err)
	}
	if _, err := f.s.FinishEvent(context.Background(), id, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("event ladders award no points: %v", err)
	}
}

func TestClosingEmptiesQueueAndRestartCancelsOffers(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	id := f.ladder(ModeSeason)
	must(t, f.s.Join(ctx, who("1"), id))
	_, err := f.s.UpdateLadder(ctx, id, LadderInput{Open: boolp(false), Participation: intp(2)})
	must(t, err)
	if f.s.queued(id) != 0 {
		t.Fatal("closed ladder kept its queue")
	}
	if err := f.s.Join(ctx, who("1"), id); !errors.Is(err, ErrInvalid) {
		t.Fatalf("joined a closed ladder: %v", err)
	}
	_, err = f.s.UpdateLadder(ctx, id, LadderInput{Open: boolp(true)})
	must(t, err)
	must(t, f.s.Join(ctx, who("1"), id))
	must(t, f.s.Join(ctx, who("2"), id))
	if len(f.s.open()) != 1 {
		t.Fatal("no offer")
	}
	s2 := f.reload()
	if len(s2.State().Matches) != 0 || s2.State().Recent[0].State != StateCancelled {
		t.Fatalf("offer survived restart: %+v", s2.State())
	}
	if s2.State().Ladders[0].Participation != 2 {
		t.Fatal("settings not stored")
	}
}

// Players who joined but have not played yet are listed (unranked, at the
// starting rating), but get no event points.
func TestNewcomersOnLeaderboard(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	x, err := f.s.CreateSeason(ctx, "Winter")
	must(t, err)
	l, err := f.s.CreateLadder(ctx, LadderInput{Name: "SF6", Mode: ModeSeasonEvents, SeasonID: &x.ID, Open: boolp(true)})
	must(t, err)
	f.play(l.ID, "1", "2")
	must(t, f.s.Join(ctx, who("3"), l.ID))

	check := func(s *Service) {
		t.Helper()
		st := s.State().Ladders[0].Standings
		if len(st) != 3 || st[0].Place != 1 || st[1].Place != 2 || st[2].UserID != "3" || st[2].Place != 0 || st[2].Rating != 1500 {
			t.Fatalf("standings %+v", st)
		}
	}
	check(f.s)
	f.s.Leave("3")
	check(f.s)        // still listed after leaving the queue
	check(f.reload()) // and after a restart

	rows, err := f.s.FinishEvent(ctx, l.ID, "")
	must(t, err)
	if len(rows) != 2 {
		t.Fatalf("points for players without a match: %+v", rows)
	}
}

func TestUndoMatchReplaysLaterMatches(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	l := f.ladder(ModeEvent)
	m1 := f.play(l, "1", "2")
	f.clk.add(time.Minute)
	f.play(l, "1", "3")
	f.clk.add(time.Minute)
	m3 := f.play(l, "3", "2")
	oldDelta := m3.Delta

	must(t, f.s.UndoMatch(ctx, m1.ID, "TO"))
	// As if only 1 beat 3, then 3 beat 2.
	d3 := EloDelta(1484, 1500)
	want := map[string]struct {
		rating float64
		w, l   int
	}{"1": {1516, 1, 0}, "2": {1500 - d3, 0, 1}, "3": {1484 + d3, 1, 1}}
	check := func(s *Service) {
		t.Helper()
		for id, w := range want {
			r := s.ratings[ratingKey{l, 1, f.event, id}]
			if r == nil || r.Rating != w.rating || r.Wins != w.w || r.Losses != w.l {
				t.Fatalf("player %s: %+v, want %+v", id, r, w)
			}
		}
		var got *Match
		for _, m := range s.State().Recent {
			if m.ID == m3.ID {
				got = m
			}
			if m.ID == m1.ID && m.State != StateVoided {
				t.Fatalf("undone match is %s", m.State)
			}
		}
		if got == nil || got.Delta != d3 || got.Delta == oldDelta {
			t.Fatalf("later match delta %+v (was %v, want %v)", got, oldDelta, d3)
		}
	}
	check(f.s)
	check(f.reload())
	if err := f.s.UndoMatch(ctx, m1.ID, "TO"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("undo twice: %v", err)
	}
}

func TestResetLadder(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	l := f.ladder(ModeEvent)
	f.play(l, "1", "2")
	f.clk.add(time.Minute)
	must(t, f.s.Join(ctx, who("3"), l))
	must(t, f.s.Join(ctx, who("4"), l))
	if len(f.s.open()) != 1 {
		t.Fatalf("open %+v", f.s.open())
	}
	must(t, f.s.Join(ctx, who("5"), l)) // waits in the queue

	must(t, f.s.ResetLadder(ctx, l, "TO"))
	st := f.s.State()
	if len(st.Matches) != 0 {
		t.Fatalf("running match kept: %+v", st.Matches)
	}
	for _, m := range st.Recent {
		if m.State == StateDone {
			t.Fatalf("match still counts: %+v", m)
		}
	}
	// Only the queued player is listed, fresh.
	board := st.Ladders[0].Standings
	if len(board) != 1 || board[0].UserID != "5" || board[0].Place != 0 || board[0].Rating != 1500 {
		t.Fatalf("standings after reset %+v", board)
	}
	if got := f.reload().State().Ladders[0].Standings; len(got) != 1 {
		t.Fatalf("after restart %+v", got)
	}
	// Play goes on from scratch.
	f.s.Leave("5")
	f.play(l, "1", "2")
	if b := f.s.State().Ladders[0].Standings; b[0].UserID != "1" || b[0].Rating != 1516 {
		t.Fatalf("after new match %+v", b)
	}
}
