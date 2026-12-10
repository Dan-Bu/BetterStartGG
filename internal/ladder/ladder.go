// Package ladder runs local matchmaking with Elo ratings: players log in
// with start.gg, queue for a ladder (one per game), get matched with
// someone of similar rating, accept within a short window, play and report.
// One player reports, the other confirms (or it confirms itself after a few
// minutes); disputes go to the TO.
//
// Ratings live per ladder and season, and in the event modes per event:
//
//   - season:        one rating per player until the TO ends the season.
//   - season_events: a fresh rating every event; when the TO finishes an
//     event, its places award points, booked into a named season the TO
//     picks for the ladder; points add up over that season.
//   - event:         a fresh rating every event, nothing carried over.
//
// The queue lives in memory (a restart empties it); ladders, ratings,
// matches and points are stored.
package ladder

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Dan-Bu/BetterStartGG/internal/store"
)

// Mode decides how long ratings live.
type Mode string

const (
	ModeSeason       Mode = "season"
	ModeSeasonEvents Mode = "season_events"
	ModeEvent        Mode = "event"
)

// Match states.
const (
	StateAccept    = "accept"    // waiting for both players to accept
	StatePlaying   = "playing"   // both accepted
	StateReported  = "reported"  // one player reported, the other confirms
	StateDisputed  = "disputed"  // the other player disagreed: TO decides
	StateDone      = "done"      // result counted
	StateCancelled = "cancelled" // not played (no accept, declined, TO)
	StateVoided    = "voided"    // counted once, undone by a TO (or a ladder reset)
)

// Timing and rating constants.
const (
	AcceptWindow    = 30 * time.Second
	ConfirmWindow   = 3 * time.Minute
	PresenceTimeout = 75 * time.Second
	StartRating     = 1500.0
	KFactor         = 32.0
	// The allowed rating gap starts at baseGap and widens every second of
	// waiting, so nobody waits long at a small local.
	baseGap   = 100.0
	gapPerSec = 15.0
	// A rematch against the last opponent waits until both waited this long.
	rematchAfter = 2 * time.Minute
)

// DefaultPoints are the points per place in season_events mode: the top 10
// score, everyone else who played gets the participation points (default 1).
var DefaultPoints = []int{20, 16, 13, 11, 9, 7, 5, 4, 3, 2}

// Errors returned to the API.
var (
	ErrInvalid  = errors.New("invalid")
	ErrNotFound = errors.New("not found")
)

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// Ladder is one queue with its own ratings, usually one per game.
type Ladder struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Game   string `json:"game"`
	Mode   Mode   `json:"mode"`
	BestOf int    `json:"bestOf"`
	// Points per place when an event finishes (season_events); places past
	// the table get Participation points.
	Points        []int `json:"points"`
	Participation int   `json:"participation"`
	Season        int   `json:"season"`
	// SeasonID is the named season this ladder's events are booked into
	// (season_events).
	SeasonID int64 `json:"seasonId,omitempty"`
	Open     bool  `json:"open"` // queue open
}

// Season is a named season that ladder events are booked into.
type Season struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Events int    `json:"events"` // ladder events booked into it
}

// Player is a ladder player as seen in a match.
type Player struct {
	UserID string  `json:"userId"`
	Tag    string  `json:"tag"`
	Rating float64 `json:"rating"` // before the match
}

// Match is one ladder match. Times are Unix milliseconds.
type Match struct {
	ID          int64     `json:"id"`
	LadderID    int64     `json:"ladderId"`
	Season      int       `json:"season"`
	Scope       string    `json:"scope"`
	BestOf      int       `json:"bestOf"`
	Players     [2]Player `json:"players"`
	State       string    `json:"state"`
	CreatedAt   int64     `json:"createdAt"`
	AcceptBy    int64     `json:"acceptBy,omitempty"`
	Accepted    [2]bool   `json:"accepted"`
	QueuedSince [2]int64  `json:"-"` // to put accepters back where they were
	ReportedBy  string    `json:"reportedBy,omitempty"`
	Score       [2]int    `json:"score"`
	ConfirmBy   int64     `json:"confirmBy,omitempty"`
	Winner      int       `json:"winner"` // player index, -1 before a result
	Delta       float64   `json:"delta,omitempty"`
	FinishedAt  int64     `json:"finishedAt,omitempty"`
	Note        string    `json:"note,omitempty"`
}

// queueEntry is a player waiting in a ladder's queue.
type queueEntry struct {
	LadderID int64
	UserID   string
	Tag      string
	Since    time.Time
}

type ratingKey struct {
	ladder int64
	season int
	scope  string
	user   string
}

// Publisher broadcasts the ladder state (live.Hub).
type Publisher interface{ Publish(eventType string, v any) }

// Options configures the service.
type Options struct {
	// Event returns the current event's key and display name (the
	// configured tournament); ratings of the event modes belong to it.
	Event func() (key, name string)
	Now   func() time.Time
}

// Service is the ladder.
type Service struct {
	store *store.Store
	pub   Publisher
	opts  Options

	mu      sync.Mutex
	ladders map[int64]*Ladder
	ratings map[ratingKey]*store.RatingRow
	matches map[int64]*Match // open matches (not done/cancelled)
	recent  []*Match         // last finished matches, newest first
	queue   []*queueEntry
	seen    map[string]time.Time           // user → last request
	lastOpp map[string]string              // user → last opponent
	points  map[int64][]store.SeasonPoints // season ID → totals
	seasons map[int64]*Season
}

// New loads the ladders from the store.
func New(ctx context.Context, st *store.Store, pub Publisher, opts Options) (*Service, error) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Event == nil {
		opts.Event = func() (string, string) { return "", "" }
	}
	s := &Service{
		store: st, pub: pub, opts: opts,
		ladders: map[int64]*Ladder{},
		ratings: map[ratingKey]*store.RatingRow{},
		matches: map[int64]*Match{},
		seen:    map[string]time.Time{},
		lastOpp: map[string]string{},
		points:  map[int64][]store.SeasonPoints{},
		seasons: map[int64]*Season{},
	}
	seasons, err := st.LadderSeasons(ctx)
	if err != nil {
		return nil, err
	}
	counts, err := st.LadderSeasonEvents(ctx)
	if err != nil {
		return nil, err
	}
	for _, x := range seasons {
		s.seasons[x.ID] = &Season{ID: x.ID, Name: x.Name, Events: counts[x.ID]}
		if err := s.loadPoints(ctx, x.ID); err != nil {
			return nil, err
		}
	}
	rows, err := st.Ladders(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		var l Ladder
		if err := json.Unmarshal(r.Data, &l); err != nil {
			return nil, err
		}
		l.ID = r.ID
		s.ladders[l.ID] = &l
		if l.Mode == ModeSeasonEvents && l.SeasonID == 0 {
			// Points from before named seasons were moved into one.
			for _, x := range seasons {
				if x.OldLadder == l.ID && x.OldSeason == l.Season {
					l.SeasonID = x.ID
					_, _ = s.saveLadder(ctx, &l)
				}
			}
		}
		if err := s.loadSeason(ctx, &l); err != nil {
			return nil, err
		}
	}
	open, err := st.LadderMatches(ctx, []string{StateAccept, StatePlaying, StateReported, StateDisputed}, 1000)
	if err != nil {
		return nil, err
	}
	for _, raw := range open {
		var m Match
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, err
		}
		if m.State == StateAccept {
			// The queue is gone after a restart; so is this offer.
			m.State, m.Note, m.FinishedAt = StateCancelled, "BetterStartGG restarted", s.nowMS()
			s.saveMatch(ctx, &m)
			continue
		}
		s.matches[m.ID] = &m
	}
	if err := s.reloadRecentLocked(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// reloadRecentLocked reads the last finished matches from the store.
func (s *Service) reloadRecentLocked(ctx context.Context) error {
	finished, err := s.store.LadderMatches(ctx, []string{StateDone, StateCancelled, StateVoided}, 30)
	if err != nil {
		return err
	}
	s.recent = s.recent[:0]
	for _, raw := range finished {
		var m Match
		if json.Unmarshal(raw, &m) == nil {
			s.recent = append(s.recent, &m)
		}
	}
	return nil
}

func (s *Service) loadSeason(ctx context.Context, l *Ladder) error {
	rs, err := s.store.Ratings(ctx, l.ID, l.Season)
	if err != nil {
		return err
	}
	for i := range rs {
		r := rs[i]
		s.ratings[ratingKey{r.LadderID, r.Season, r.Scope, r.UserID}] = &r
	}
	return nil
}

func (s *Service) loadPoints(ctx context.Context, seasonID int64) error {
	pts, err := s.store.LadderSeasonPoints(ctx, seasonID)
	if err != nil {
		return err
	}
	s.points[seasonID] = pts
	return nil
}

// CreateSeason adds a named season for season_events ladders.
func (s *Service) CreateSeason(ctx context.Context, name string) (*Season, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, invalid("give the season a name")
	}
	if len(name) > 60 {
		return nil, invalid("season name is too long")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range s.seasons {
		if strings.EqualFold(x.Name, name) {
			return nil, invalid("there already is a season called %s", x.Name)
		}
	}
	id, err := s.store.CreateLadderSeason(ctx, name)
	if err != nil {
		return nil, err
	}
	x := &Season{ID: id, Name: name}
	s.seasons[id] = x
	s.points[id] = nil
	s.publishLocked()
	return x, nil
}

func (s *Service) now() time.Time { return s.opts.Now() }
func (s *Service) nowMS() int64   { return s.now().UnixMilli() }

// scopeOf is where a ladder's ratings live right now.
func (s *Service) scopeOf(l *Ladder) string {
	if l.Mode == ModeSeason {
		return ""
	}
	if key, _ := s.opts.Event(); key != "" {
		return key
	}
	return "day:" + s.now().Format("2006-01-02")
}

// ---------------------------------------------------------------- TO: ladders

// LadderInput is what the TO sets.
type LadderInput struct {
	Name          string `json:"name"`
	Game          string `json:"game"`
	Mode          Mode   `json:"mode"`
	BestOf        int    `json:"bestOf"`
	Points        []int  `json:"points"`
	Participation *int   `json:"participation"`
	SeasonID      *int64 `json:"seasonId"`
	Open          *bool  `json:"open"`
}

func (in LadderInput) apply(l *Ladder) error {
	if name := strings.TrimSpace(in.Name); name != "" {
		l.Name = name
	}
	if l.Name == "" {
		return invalid("give the ladder a name")
	}
	if len(l.Name) > 80 {
		return invalid("name is too long")
	}
	l.Game = strings.TrimSpace(in.Game)
	switch in.Mode {
	case ModeSeason, ModeSeasonEvents, ModeEvent:
		l.Mode = in.Mode
	case "":
		if l.Mode == "" {
			l.Mode = ModeSeason
		}
	default:
		return invalid("unknown mode %q", in.Mode)
	}
	if in.BestOf != 0 {
		if in.BestOf < 1 || in.BestOf > 13 || in.BestOf%2 == 0 {
			return invalid("best of must be an odd number from 1 to 13")
		}
		l.BestOf = in.BestOf
	}
	if l.BestOf == 0 {
		l.BestOf = 5
	}
	if in.Points != nil {
		if len(in.Points) > 64 {
			return invalid("at most 64 places get points")
		}
		for _, p := range in.Points {
			if p < 0 || p > 10000 {
				return invalid("points must be between 0 and 10000")
			}
		}
		l.Points = in.Points
	}
	if l.Points == nil {
		l.Points = append([]int(nil), DefaultPoints...)
	}
	if in.Participation != nil {
		if *in.Participation < 0 || *in.Participation > 10000 {
			return invalid("participation points must be between 0 and 10000")
		}
		l.Participation = *in.Participation
	}
	if in.Open != nil {
		l.Open = *in.Open
	}
	if in.SeasonID != nil {
		l.SeasonID = *in.SeasonID
	}
	return nil
}

// checkSeason makes sure a season_events ladder has a season to book into.
func (s *Service) checkSeason(l *Ladder) error {
	if l.Mode != ModeSeasonEvents {
		return nil
	}
	if l.SeasonID == 0 {
		return invalid("pick or add the season this ladder's events count for")
	}
	if _, ok := s.seasons[l.SeasonID]; !ok {
		return invalid("that season does not exist")
	}
	return nil
}

// CreateLadder adds a ladder (closed until the TO opens it, unless Open is set).
func (s *Service) CreateLadder(ctx context.Context, in LadderInput) (*Ladder, error) {
	l := &Ladder{Season: 1, Participation: 1}
	if err := in.apply(l); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkSeason(l); err != nil {
		return nil, err
	}
	id, err := s.saveLadder(ctx, l)
	if err != nil {
		return nil, err
	}
	l.ID = id
	s.ladders[id] = l
	s.publishLocked()
	return l, nil
}

// UpdateLadder changes a ladder's settings. Closing it empties its queue.
func (s *Service) UpdateLadder(ctx context.Context, id int64, in LadderInput) (*Ladder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.ladders[id]
	if !ok {
		return nil, ErrNotFound
	}
	l := *cur
	if err := in.apply(&l); err != nil {
		return nil, err
	}
	if err := s.checkSeason(&l); err != nil {
		return nil, err
	}
	if _, err := s.saveLadder(ctx, &l); err != nil {
		return nil, err
	}
	*cur = l
	if !l.Open {
		s.dropQueue(func(e *queueEntry) bool { return e.LadderID == id })
	}
	s.publishLocked()
	return cur, nil
}

// ArchiveLadder removes a ladder from the list (its history stays stored).
func (s *Service) ArchiveLadder(ctx context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.ladders[id]; !ok {
		return ErrNotFound
	}
	for _, m := range s.matches {
		if m.LadderID == id {
			return invalid("finish or cancel its open matches first")
		}
	}
	if err := s.store.ArchiveLadder(ctx, id); err != nil {
		return err
	}
	delete(s.ladders, id)
	s.dropQueue(func(e *queueEntry) bool { return e.LadderID == id })
	s.publishLocked()
	return nil
}

func (s *Service) saveLadder(ctx context.Context, l *Ladder) (int64, error) {
	b, _ := json.Marshal(l)
	return s.store.SaveLadder(ctx, l.ID, b)
}

// EndSeason starts the next season: ratings and points start over.
func (s *Service) EndSeason(ctx context.Context, id int64) (*Ladder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.ladders[id]
	if !ok {
		return nil, ErrNotFound
	}
	switch l.Mode {
	case ModeEvent:
		return nil, invalid("this ladder starts over every event; it has no seasons")
	case ModeSeasonEvents:
		return nil, invalid("this ladder books its events into a named season; pick another season in its settings")
	}
	next := *l
	next.Season++
	if _, err := s.saveLadder(ctx, &next); err != nil {
		return nil, err
	}
	*l = next
	if err := s.loadSeason(ctx, l); err != nil {
		return nil, err
	}
	s.publishLocked()
	return l, nil
}

// FinishEvent awards the season points for an event's ladder places
// (season_events). scope "" means the current event. Running it again
// replaces that event's points.
func (s *Service) FinishEvent(ctx context.Context, id int64, scope string) ([]store.PointsRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.ladders[id]
	if !ok {
		return nil, ErrNotFound
	}
	if l.Mode != ModeSeasonEvents {
		return nil, invalid("only ladders that collect points over a season award points per event")
	}
	if err := s.checkSeason(l); err != nil {
		return nil, err
	}
	if scope == "" {
		scope = s.scopeOf(l)
	}
	standings := s.standingsLocked(l, scope, false)
	if len(standings) == 0 {
		return nil, invalid("nobody has played a ladder match at this event yet")
	}
	rows := make([]store.PointsRow, 0, len(standings))
	for _, st := range standings {
		pts := l.Participation
		if st.Place-1 < len(l.Points) {
			pts = l.Points[st.Place-1]
		}
		rows = append(rows, store.PointsRow{UserID: st.UserID, Tag: st.Tag, Place: st.Place, Points: pts})
	}
	before, err := s.store.LadderEventBooked(ctx, l.ID, scope)
	if err != nil {
		return nil, err
	}
	if err := s.store.BookEventPoints(ctx, l.SeasonID, l.ID, scope, rows); err != nil {
		return nil, err
	}
	// The event may have moved here from another season: refresh both.
	for _, id := range []int64{before, l.SeasonID} {
		if _, ok := s.seasons[id]; ok {
			if err := s.loadPoints(ctx, id); err != nil {
				return nil, err
			}
		}
	}
	counts, err := s.store.LadderSeasonEvents(ctx)
	if err != nil {
		return nil, err
	}
	for id, x := range s.seasons {
		x.Events = counts[id]
	}
	s.publishLocked()
	return rows, nil
}

// ---------------------------------------------------------------- players

// Who is a logged-in player.
type Who struct {
	UserID string
	Tag    string
}

// Touch records that a player's device is still there (any request).
func (s *Service) Touch(userID string) {
	if userID == "" {
		return
	}
	s.mu.Lock()
	s.seen[userID] = s.now()
	s.mu.Unlock()
}

// Join puts a player in a ladder's queue.
func (s *Service) Join(ctx context.Context, who Who, ladderID int64) error {
	if who.UserID == "" {
		return invalid("log in with your own start.gg account to play")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.ladders[ladderID]
	if !ok {
		return ErrNotFound
	}
	if !l.Open {
		return invalid("%s is closed right now", l.Name)
	}
	if m := s.blockingMatch(who.UserID); m != nil {
		switch m.State {
		case StateAccept:
			return invalid("you have a match waiting for you to accept")
		case StateReported:
			return invalid("confirm the result of your last match first")
		default:
			return invalid("report your current match first")
		}
	}
	s.dropQueue(func(e *queueEntry) bool { return e.UserID == who.UserID })
	s.seen[who.UserID] = s.now()
	s.queue = append(s.queue, &queueEntry{LadderID: ladderID, UserID: who.UserID, Tag: who.Tag, Since: s.now()})
	// First time in this ladder (season / event): list them on the
	// leaderboard right away, at the starting rating.
	scope := s.scopeOf(l)
	if _, ok := s.ratings[ratingKey{l.ID, l.Season, scope, who.UserID}]; !ok {
		r := s.ratingLocked(l.ID, l.Season, scope, Player{UserID: who.UserID, Tag: who.Tag})
		r.LastAt = s.now().Unix()
		if err := s.store.SaveRating(ctx, *r); err != nil {
			log.Printf("ladder: save rating: %v", err)
		}
	}
	s.matchmakeLocked(ctx)
	s.publishLocked()
	return nil
}

// Leave takes a player out of the queue.
func (s *Service) Leave(userID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dropQueue(func(e *queueEntry) bool { return e.UserID == userID }) {
		s.publishLocked()
	}
}

// blockingMatch is an open match that keeps the player from queueing.
func (s *Service) blockingMatch(userID string) *Match {
	for _, m := range s.matches {
		i := m.index(userID)
		if i < 0 {
			continue
		}
		switch m.State {
		case StateAccept, StatePlaying:
			return m
		case StateReported:
			if m.ReportedBy != userID {
				return m
			}
		}
	}
	return nil
}

func (m *Match) index(userID string) int {
	for i, p := range m.Players {
		if p.UserID == userID {
			return i
		}
	}
	return -1
}

func (s *Service) playerMatch(userID string, matchID int64) (*Match, int, error) {
	m, ok := s.matches[matchID]
	if !ok {
		return nil, -1, ErrNotFound
	}
	i := m.index(userID)
	if i < 0 {
		return nil, -1, invalid("this is not your match")
	}
	return m, i, nil
}

// Accept answers a "match found": accept or decline.
func (s *Service) Accept(ctx context.Context, userID string, matchID int64, accept bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, i, err := s.playerMatch(userID, matchID)
	if err != nil {
		return err
	}
	if m.State != StateAccept {
		return invalid("this match is no longer waiting for an answer")
	}
	s.seen[userID] = s.now()
	if !accept {
		m.Accepted[i] = false
		s.cancelOfferLocked(ctx, m, m.Players[i].Tag+" declined")
		s.publishLocked()
		return nil
	}
	m.Accepted[i] = true
	if m.Accepted[0] && m.Accepted[1] {
		m.State, m.AcceptBy = StatePlaying, 0
	}
	s.saveMatch(ctx, m)
	s.publishLocked()
	return nil
}

// Report enters the result of the player's match: games won by them and by
// the opponent.
func (s *Service) Report(ctx context.Context, userID string, matchID int64, mine, theirs int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, i, err := s.playerMatch(userID, matchID)
	if err != nil {
		return err
	}
	if m.State != StatePlaying && !(m.State == StateReported && m.ReportedBy == userID) {
		return invalid("this match cannot be reported now")
	}
	if err := validScore(m.BestOf, mine, theirs); err != nil {
		return err
	}
	m.Score[i], m.Score[1-i] = mine, theirs
	m.State, m.ReportedBy = StateReported, userID
	m.ConfirmBy = s.now().Add(ConfirmWindow).UnixMilli()
	s.saveMatch(ctx, m)
	s.publishLocked()
	return nil
}

func validScore(bestOf, a, b int) error {
	need := bestOf/2 + 1
	if a < 0 || b < 0 || (a != need && b != need) || a == b || a > need || b > need {
		return invalid("in a best of %d the winner has %d game(s) and the loser fewer", bestOf, need)
	}
	return nil
}

// Confirm agrees with (ok) or disputes the opponent's report.
func (s *Service) Confirm(ctx context.Context, userID string, matchID int64, ok bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, _, err := s.playerMatch(userID, matchID)
	if err != nil {
		return err
	}
	if m.State != StateReported || m.ReportedBy == userID {
		return invalid("there is no result for you to confirm")
	}
	if ok {
		s.finishLocked(ctx, m, "")
	} else {
		m.State, m.ConfirmBy = StateDisputed, 0
		m.Note = "disputed by " + m.Players[m.index(userID)].Tag
		s.saveMatch(ctx, m)
	}
	s.publishLocked()
	return nil
}

// Resolve is the TO's decision on a match: a score (p1 games, p2 games) or
// cancel.
func (s *Service) Resolve(ctx context.Context, matchID int64, score *[2]int, by string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.matches[matchID]
	if !ok {
		return ErrNotFound
	}
	if score == nil {
		m.State, m.FinishedAt, m.Note = StateCancelled, s.nowMS(), "cancelled by "+by
		s.closeLocked(ctx, m)
		s.publishLocked()
		return nil
	}
	if m.State == StateAccept {
		return invalid("this match has not started")
	}
	if err := validScore(m.BestOf, score[0], score[1]); err != nil {
		return err
	}
	m.Score = *score
	s.finishLocked(ctx, m, "result set by "+by)
	s.publishLocked()
	return nil
}

// finishLocked counts a reported result.
func (s *Service) finishLocked(ctx context.Context, m *Match, note string) {
	w := 0
	if m.Score[1] > m.Score[0] {
		w = 1
	}
	ra := s.ratingLocked(m.LadderID, m.Season, m.Scope, m.Players[0])
	rb := s.ratingLocked(m.LadderID, m.Season, m.Scope, m.Players[1])
	// Ratings may have moved since the match was made (other matches).
	delta := EloDelta(pick(w == 0, ra.Rating, rb.Rating), pick(w == 0, rb.Rating, ra.Rating))
	now := s.now().Unix()
	for i, r := range []*store.RatingRow{ra, rb} {
		if i == w {
			r.Rating += delta
			r.Wins++
		} else {
			r.Rating -= delta
			r.Losses++
		}
		r.LastAt = now
		if err := s.store.SaveRating(ctx, *r); err != nil {
			log.Printf("ladder: save rating: %v", err)
		}
	}
	m.Winner, m.Delta, m.State, m.FinishedAt, m.Note = w, delta, StateDone, s.nowMS(), note
	s.lastOpp[m.Players[0].UserID] = m.Players[1].UserID
	s.lastOpp[m.Players[1].UserID] = m.Players[0].UserID
	s.closeLocked(ctx, m)
}

// UndoMatch takes a counted result back (TO): the match no longer counts and
// the ratings of its ladder event are recalculated from all other matches in
// the order they were played, so every later match is adjusted too.
func (s *Service) UndoMatch(ctx context.Context, matchID int64, by string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := s.store.LadderMatch(ctx, matchID)
	if errors.Is(err, store.ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	var m Match
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	if m.State != StateDone {
		return invalid("only counted results can be undone")
	}
	m.State, m.Note = StateVoided, "undone by "+by
	s.saveMatch(ctx, &m)
	if err := s.replayLocked(ctx, m.LadderID, m.Season, m.Scope, true); err != nil {
		return err
	}
	if err := s.reloadRecentLocked(ctx); err != nil {
		return err
	}
	s.publishLocked()
	return nil
}

// ResetLadder starts the ladder's current event (or season) over (TO):
// running matches are cancelled, counted ones no longer count, everyone is
// back at the start rating. Players in the queue stay there.
func (s *Service) ResetLadder(ctx context.Context, id int64, by string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.ladders[id]
	if !ok {
		return ErrNotFound
	}
	scope := s.scopeOf(l)
	note := "ladder reset by " + by
	for _, m := range s.sortedMatches() {
		if m.LadderID == id && m.Season == l.Season && m.Scope == scope {
			m.State, m.FinishedAt, m.Note, m.AcceptBy = StateCancelled, s.nowMS(), note, 0
			s.closeLocked(ctx, m)
		}
	}
	done, err := s.store.LadderMatchesOf(ctx, id, StateDone)
	if err != nil {
		return err
	}
	for _, raw := range done {
		var m Match
		if json.Unmarshal(raw, &m) != nil || m.Season != l.Season || m.Scope != scope {
			continue
		}
		m.State, m.Note = StateVoided, note
		s.saveMatch(ctx, &m)
	}
	if err := s.replayLocked(ctx, id, l.Season, scope, false); err != nil {
		return err
	}
	for _, e := range s.queue {
		if e.LadderID == id {
			r := s.ratingLocked(id, l.Season, scope, Player{UserID: e.UserID, Tag: e.Tag})
			if err := s.store.SaveRating(ctx, *r); err != nil {
				return err
			}
		}
	}
	for u := range s.lastOpp {
		delete(s.lastOpp, u) // no rematch wait after a fresh start
	}
	if err := s.reloadRecentLocked(ctx); err != nil {
		return err
	}
	s.publishLocked()
	return nil
}

// replayLocked recalculates one ladder event's (or season's) ratings from
// its counted matches, in the order they finished, and stores each match's
// new rating change. keepPlayers keeps everyone who joined, at the start
// rating if they have no counted match left.
func (s *Service) replayLocked(ctx context.Context, ladderID int64, season int, scope string, keepPlayers bool) error {
	raws, err := s.store.LadderMatchesOf(ctx, ladderID, StateDone)
	if err != nil {
		return err
	}
	var ms []*Match
	for _, raw := range raws {
		var m Match
		if json.Unmarshal(raw, &m) == nil && m.Season == season && m.Scope == scope {
			ms = append(ms, &m)
		}
	}
	sort.SliceStable(ms, func(i, j int) bool { return ms[i].FinishedAt < ms[j].FinishedAt })

	byUser := map[string]*store.RatingRow{}
	var order []*store.RatingRow
	get := func(userID, tag string) *store.RatingRow {
		r, ok := byUser[userID]
		if !ok {
			r = &store.RatingRow{LadderID: ladderID, Season: season, Scope: scope, UserID: userID, Tag: tag, Rating: StartRating}
			byUser[userID] = r
			order = append(order, r)
		}
		if tag != "" {
			r.Tag = tag
		}
		return r
	}
	if keepPlayers {
		old, err := s.store.Ratings(ctx, ladderID, season)
		if err != nil {
			return err
		}
		for _, r := range old {
			if r.Scope == scope {
				get(r.UserID, r.Tag).LastAt = r.LastAt
			}
		}
	}
	for _, m := range ms {
		ra, rb := get(m.Players[0].UserID, m.Players[0].Tag), get(m.Players[1].UserID, m.Players[1].Tag)
		w := m.Winner
		delta := EloDelta(pick(w == 0, ra.Rating, rb.Rating), pick(w == 0, rb.Rating, ra.Rating))
		for i, r := range []*store.RatingRow{ra, rb} {
			if i == w {
				r.Rating += delta
				r.Wins++
			} else {
				r.Rating -= delta
				r.Losses++
			}
			r.LastAt = m.FinishedAt / 1000
		}
		if m.Delta != delta {
			m.Delta = delta
			s.saveMatch(ctx, m)
		}
	}
	rows := make([]store.RatingRow, len(order))
	for i, r := range order {
		rows[i] = *r
	}
	if err := s.store.ReplaceRatings(ctx, ladderID, season, scope, rows); err != nil {
		return err
	}
	for k := range s.ratings {
		if k.ladder == ladderID && k.season == season && k.scope == scope {
			delete(s.ratings, k)
		}
	}
	for _, r := range order {
		s.ratings[ratingKey{ladderID, season, scope, r.UserID}] = r
	}
	return nil
}

func pick(c bool, a, b float64) float64 {
	if c {
		return a
	}
	return b
}

// EloDelta is what the winner gains (and the loser loses).
func EloDelta(winner, loser float64) float64 {
	expected := 1 / (1 + math.Pow(10, (loser-winner)/400))
	return math.Round(KFactor*(1-expected)*10) / 10
}

func (s *Service) ratingLocked(ladderID int64, season int, scope string, p Player) *store.RatingRow {
	k := ratingKey{ladderID, season, scope, p.UserID}
	r, ok := s.ratings[k]
	if !ok {
		r = &store.RatingRow{LadderID: ladderID, Season: season, Scope: scope, UserID: p.UserID, Tag: p.Tag, Rating: StartRating}
		s.ratings[k] = r
	}
	if p.Tag != "" {
		r.Tag = p.Tag
	}
	return r
}

func (s *Service) currentRating(l *Ladder, userID string) float64 {
	if r, ok := s.ratings[ratingKey{l.ID, l.Season, s.scopeOf(l), userID}]; ok {
		return r.Rating
	}
	return StartRating
}

// closeLocked stores a finished/cancelled match and moves it to recent.
func (s *Service) closeLocked(ctx context.Context, m *Match) {
	s.saveMatch(ctx, m)
	delete(s.matches, m.ID)
	s.recent = append([]*Match{m}, s.recent...)
	if len(s.recent) > 30 {
		s.recent = s.recent[:30]
	}
}

// cancelOfferLocked ends an unanswered or declined offer: whoever accepted
// goes back to the queue where they were; the others leave the queue.
func (s *Service) cancelOfferLocked(ctx context.Context, m *Match, note string) {
	m.State, m.FinishedAt, m.Note, m.AcceptBy = StateCancelled, s.nowMS(), note, 0
	for i, p := range m.Players {
		if !m.Accepted[i] {
			continue
		}
		if l, ok := s.ladders[m.LadderID]; ok && l.Open {
			s.queue = append(s.queue, &queueEntry{
				LadderID: m.LadderID, UserID: p.UserID, Tag: p.Tag, Since: time.UnixMilli(m.QueuedSince[i]),
			})
			s.seen[p.UserID] = s.now()
		}
	}
	sort.SliceStable(s.queue, func(a, b int) bool { return s.queue[a].Since.Before(s.queue[b].Since) })
	s.closeLocked(ctx, m)
}

func (s *Service) saveMatch(ctx context.Context, m *Match) {
	b, _ := json.Marshal(m)
	id, err := s.store.SaveLadderMatch(ctx, m.ID, m.LadderID, m.State, b)
	if err != nil {
		log.Printf("ladder: save match: %v", err)
		return
	}
	if m.ID == 0 {
		m.ID = id
		// Store the ID inside the JSON too.
		b, _ = json.Marshal(m)
		_, _ = s.store.SaveLadderMatch(ctx, m.ID, m.LadderID, m.State, b)
	}
}

// dropQueue removes matching entries; reports whether any were removed.
func (s *Service) dropQueue(match func(*queueEntry) bool) bool {
	kept := s.queue[:0]
	removed := false
	for _, e := range s.queue {
		if match(e) {
			removed = true
			continue
		}
		kept = append(kept, e)
	}
	for i := len(kept); i < len(s.queue); i++ {
		s.queue[i] = nil
	}
	s.queue = kept
	return removed
}

// ---------------------------------------------------------------- clock

// Run ticks once a second: timeouts and matchmaking.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Tick(ctx)
		}
	}
}

// Tick handles everything time-based. Exported for tests.
func (s *Service) Tick(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	changed := s.dropQueue(func(e *queueEntry) bool {
		return now.Sub(s.seen[e.UserID]) > PresenceTimeout
	})
	for _, m := range s.sortedMatches() {
		switch {
		case m.State == StateAccept && now.UnixMilli() >= m.AcceptBy:
			var missing []string
			for i, p := range m.Players {
				if !m.Accepted[i] {
					missing = append(missing, p.Tag)
				}
			}
			s.cancelOfferLocked(ctx, m, "no answer from "+strings.Join(missing, " and "))
			changed = true
		case m.State == StateReported && now.UnixMilli() >= m.ConfirmBy:
			s.finishLocked(ctx, m, "confirmed automatically")
			changed = true
		}
	}
	if s.matchmakeLocked(ctx) {
		changed = true
	}
	if changed {
		s.publishLocked()
	}
}

func (s *Service) sortedMatches() []*Match {
	out := make([]*Match, 0, len(s.matches))
	for _, m := range s.matches {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// gap is how far apart two ratings may be after waiting w.
func gap(w time.Duration) float64 { return baseGap + gapPerSec*w.Seconds() }

// matchmakeLocked pairs waiting players. The longest-waiting player gets
// the closest rating within the allowed gap (the larger of the two
// players' gaps, so a long wait is not reset by a newcomer).
func (s *Service) matchmakeLocked(ctx context.Context) bool {
	now := s.now()
	made := false
	for {
		var bestA, bestB *queueEntry
		bestDiff := math.Inf(1)
		for ai, a := range s.queue {
			l := s.ladders[a.LadderID]
			if l == nil || !l.Open {
				continue
			}
			ra := s.currentRating(l, a.UserID)
			for _, b := range s.queue[ai+1:] {
				if b.LadderID != a.LadderID {
					continue
				}
				waitA, waitB := now.Sub(a.Since), now.Sub(b.Since)
				if s.lastOpp[a.UserID] == b.UserID && (waitA < rematchAfter || waitB < rematchAfter) {
					continue
				}
				diff := math.Abs(ra - s.currentRating(l, b.UserID))
				if diff > math.Max(gap(waitA), gap(waitB)) {
					continue
				}
				if diff < bestDiff {
					bestA, bestB, bestDiff = a, b, diff
				}
			}
			if bestA != nil {
				break // the longest waiter that can be matched goes first
			}
		}
		if bestA == nil {
			return made
		}
		s.offerLocked(ctx, bestA, bestB)
		made = true
	}
}

func (s *Service) offerLocked(ctx context.Context, a, b *queueEntry) {
	l := s.ladders[a.LadderID]
	s.dropQueue(func(e *queueEntry) bool { return e == a || e == b })
	m := &Match{
		LadderID: l.ID, Season: l.Season, Scope: s.scopeOf(l), BestOf: l.BestOf,
		Players: [2]Player{
			{UserID: a.UserID, Tag: a.Tag, Rating: s.currentRating(l, a.UserID)},
			{UserID: b.UserID, Tag: b.Tag, Rating: s.currentRating(l, b.UserID)},
		},
		State:       StateAccept,
		CreatedAt:   s.nowMS(),
		AcceptBy:    s.now().Add(AcceptWindow).UnixMilli(),
		QueuedSince: [2]int64{a.Since.UnixMilli(), b.Since.UnixMilli()},
		Winner:      -1,
	}
	s.saveMatch(ctx, m)
	s.matches[m.ID] = m
}

// ---------------------------------------------------------------- state

// QueueEntry is a waiting player in the public state.
type QueueEntry struct {
	UserID string `json:"userId"`
	Tag    string `json:"tag"`
	Since  int64  `json:"since"`
}

// Standing is a place in a ladder.
type Standing struct {
	Place  int    `json:"place"` // 0: joined, no match played yet
	UserID string `json:"userId"`
	Tag    string `json:"tag"`
	Rating int    `json:"rating"`
	Wins   int    `json:"wins"`
	Losses int    `json:"losses"`
}

// PointsStanding is a place in a season's points table.
type PointsStanding struct {
	Place  int    `json:"place"`
	UserID string `json:"userId"`
	Tag    string `json:"tag"`
	Points int    `json:"points"`
	Events int    `json:"events"`
	Best   int    `json:"best"`
}

// LadderView is a ladder in the public state.
type LadderView struct {
	Ladder
	Scope     string `json:"scope"`
	EventName string `json:"eventName,omitempty"`
	// SeasonName is the season this ladder books its events into.
	SeasonName string `json:"seasonName,omitempty"`
	// EventFinished: this event's points are booked (into BookedSeason).
	EventFinished bool             `json:"eventFinished"`
	BookedSeason  int64            `json:"bookedSeason,omitempty"`
	Queue         []QueueEntry     `json:"queue"`
	Standings     []Standing       `json:"standings"`
	SeasonPoints  []PointsStanding `json:"seasonPoints,omitempty"`
}

// State is everything a ladder page or the projector shows.
type State struct {
	Now     int64        `json:"now"`
	Ladders []LadderView `json:"ladders"`
	Seasons []Season     `json:"seasons"`
	Matches []*Match     `json:"matches"` // open
	Recent  []*Match     `json:"recent"`  // finished, newest first
}

// State returns the current state.
func (s *Service) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stateLocked()
}

func (s *Service) stateLocked() State {
	st := State{Now: s.nowMS(), Ladders: []LadderView{}, Seasons: []Season{}, Matches: s.sortedMatches(), Recent: s.recent}
	for _, x := range s.seasons {
		st.Seasons = append(st.Seasons, *x)
	}
	sort.Slice(st.Seasons, func(i, j int) bool { return st.Seasons[i].ID > st.Seasons[j].ID }) // newest first
	if st.Recent == nil {
		st.Recent = []*Match{}
	}
	_, eventName := s.opts.Event()
	ids := make([]int64, 0, len(s.ladders))
	for id := range s.ladders {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		l := s.ladders[id]
		v := LadderView{Ladder: *l, Scope: s.scopeOf(l), Queue: []QueueEntry{}}
		if l.Mode != ModeSeason {
			v.EventName = eventName
		}
		for _, e := range s.queue {
			if e.LadderID == id {
				v.Queue = append(v.Queue, QueueEntry{UserID: e.UserID, Tag: e.Tag, Since: e.Since.UnixMilli()})
			}
		}
		v.Standings = s.standingsLocked(l, v.Scope, true)
		if l.Mode == ModeSeasonEvents {
			v.BookedSeason, _ = s.store.LadderEventBooked(context.Background(), l.ID, v.Scope)
			v.EventFinished = v.BookedSeason != 0
			if x, ok := s.seasons[l.SeasonID]; ok {
				v.SeasonName = x.Name
			}
			for i, p := range s.points[l.SeasonID] {
				v.SeasonPoints = append(v.SeasonPoints, PointsStanding{
					Place: i + 1, UserID: p.UserID, Tag: p.Tag, Points: p.Points, Events: p.Events, Best: p.Best,
				})
			}
		}
		st.Ladders = append(st.Ladders, v)
	}
	return st
}

// standingsLocked ranks players with at least one counted match. With
// newcomers, players who joined but have not played yet follow, unranked
// (place 0), at their starting rating.
func (s *Service) standingsLocked(l *Ladder, scope string, newcomers bool) []Standing {
	var rows, fresh []*store.RatingRow
	for k, r := range s.ratings {
		if k.ladder != l.ID || k.season != l.Season || k.scope != scope {
			continue
		}
		if r.Wins+r.Losses > 0 {
			rows = append(rows, r)
		} else if newcomers {
			fresh = append(fresh, r)
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.Rating != b.Rating {
			return a.Rating > b.Rating
		}
		if a.Wins != b.Wins {
			return a.Wins > b.Wins
		}
		if a.Losses != b.Losses {
			return a.Losses < b.Losses
		}
		return a.Tag < b.Tag
	})
	out := make([]Standing, 0, len(rows)+len(fresh))
	for i, r := range rows {
		out = append(out, Standing{Place: i + 1, UserID: r.UserID, Tag: r.Tag, Rating: int(math.Round(r.Rating)), Wins: r.Wins, Losses: r.Losses})
	}
	sort.Slice(fresh, func(i, j int) bool { return strings.ToLower(fresh[i].Tag) < strings.ToLower(fresh[j].Tag) })
	for _, r := range fresh {
		out = append(out, Standing{UserID: r.UserID, Tag: r.Tag, Rating: int(math.Round(r.Rating))})
	}
	return out
}

func (s *Service) publishLocked() {
	if s.pub != nil {
		s.pub.Publish("ladder", s.stateLocked())
	}
}
