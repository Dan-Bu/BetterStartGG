package api

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Dan-Bu/BetterStartGG/internal/actions"
	"github.com/Dan-Bu/BetterStartGG/internal/public"
	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
	"github.com/Dan-Bu/BetterStartGG/internal/syncer"
)

// ---------------------------------------------------------------- start bracket

func (s *Server) startGroup(w http.ResponseWriter, r *http.Request) {
	gid := r.PathValue("id")
	watched := false
	for _, g := range s.Poller.WatchedGroups() {
		watched = watched || g == gid
	}
	if !watched {
		writeError(w, http.StatusNotFound, "bracket not in the selected events")
		return
	}
	n, err := s.Actions.StartGroup(r.Context(), actor(r), gid)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, actions.ErrInvalid) {
			status = http.StatusConflict
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"called": n})
}

// ---------------------------------------------------------------- registration

// joinable checks that the events are selected here and have not started:
// later entrants would not be in the bracket.
func (s *Server) joinable(eventIDs []string) error {
	if len(eventIDs) == 0 {
		return errors.New("pick an event")
	}
	snap := s.Poller.Snapshot()
	if snap.Overview == nil {
		return errors.New("no tournament selected")
	}
	selected := map[string]bool{}
	for _, id := range snap.Config.EventIDs {
		selected[id] = true
	}
	for _, id := range eventIDs {
		if !selected[id] {
			return errors.New("that event is not run here")
		}
		for _, e := range snap.Overview.Events {
			if e == nil || e.Id == nil || string(*e.Id) != id {
				continue
			}
			if e.State != nil && *e.State != startgg.ActivityStateCreated {
				return errors.New(deref(e.Name) + " has already started")
			}
			// start.gg's API registers single players only; teams are made on start.gg.
			if e.TeamRosterSize != nil && deref(e.TeamRosterSize.MaxPlayers) > 1 {
				return errors.New(deref(e.Name) + " is a team event: register your team on start.gg")
			}
		}
	}
	return nil
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// register signs a start.gg user up for events. start.gg's API only accepts
// registration with a token generated for that user.
func register(r *http.Request, c *startgg.Client, userID string, eventIDs []string) (*startgg.RegisterForTournamentRegisterForTournamentParticipant, error) {
	ctx := startgg.WithPriority(r.Context(), startgg.PriorityMutation)
	ids := make([]*startgg.ID, len(eventIDs))
	for i, e := range eventIDs {
		id := startgg.ID(e)
		ids[i] = &id
	}
	tok, err := startgg.GenerateRegistrationToken(ctx, c, ids, startgg.ID(userID))
	if err != nil {
		return nil, err
	}
	if tok.GenerateRegistrationToken == nil || *tok.GenerateRegistrationToken == "" {
		return nil, errors.New("start.gg gave no registration token")
	}
	resp, err := startgg.RegisterForTournament(ctx, c, ids, tok.GenerateRegistrationToken)
	if err != nil {
		return nil, err
	}
	if resp.RegisterForTournament == nil {
		return nil, errors.New("start.gg did not register the player")
	}
	return resp.RegisterForTournament, nil
}

// registered makes the new entrants known here at once and tells the TOs.
func (s *Server) registered(r *http.Request, by string, p *startgg.RegisterForTournamentRegisterForTournamentParticipant, eventIDs []string) []syncer.Entrant {
	want := map[string]bool{}
	for _, id := range eventIDs {
		want[id] = true
	}
	var out []syncer.Entrant
	uid := ""
	if p.User != nil && p.User.Id != nil {
		uid = string(*p.User.Id)
	}
	for _, e := range p.Entrants {
		if e == nil || e.Id == nil || e.Event == nil || e.Event.Id == nil || !want[string(*e.Event.Id)] {
			continue
		}
		en := syncer.Entrant{EventID: string(*e.Event.Id), EntrantID: string(*e.Id), Name: deref(p.GamerTag), UserIDs: []string{uid}}
		s.Poller.AddToRoster(en)
		out = append(out, en)
	}
	_ = s.Store.Audit(r.Context(), by, r.RemoteAddr, "register", map[string]any{"player": deref(p.GamerTag), "events": eventIDs})
	s.Hub.Publish("notice", map[string]string{"text": deref(p.GamerTag) + " registered", "kind": "register"})
	s.Poller.RefreshRosterSoon()
	if out == nil {
		out = []syncer.Entrant{}
	}
	return out
}

// join: a logged-in player registers themselves (QR code at the venue).
func (s *Server) join(w http.ResponseWriter, r *http.Request) {
	id := identityOf(r)
	if id.Dev || id.UserID == "" {
		writeError(w, http.StatusForbidden, "log in with your own start.gg account to join")
		return
	}
	var body struct {
		EventIDs []string `json:"eventIds"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if err := s.joinable(body.EventIDs); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	// Their own login first. start.gg only lets organizers make registration
	// tokens, so a player's login is normally refused: then the TO's login
	// signs them up (the player asked for exactly this by logging in and
	// tapping Join).
	var p *startgg.RegisterForTournamentRegisterForTournamentParticipant
	c, err := s.Auth.ClientFor(r.Context(), id.Session)
	if err == nil {
		p, err = register(r, c, id.UserID, body.EventIDs)
	}
	if err != nil && startgg.KindOf(err) != startgg.KindNetwork {
		log.Printf("join: %s's own login cannot register (%v); trying the TO's", id.Name, err)
		if !s.Auth.HasPollToken() {
			writeError(w, http.StatusForbidden, "start.gg only lets organizers sign players up, and no TO is logged in here. Ask a TO to add you.")
			return
		}
		// The TO's login also works while registration is closed. Through
		// the internet only while it is open, so nobody joins from outside
		// after the TO closed it.
		if public.Is(r) {
			open, oerr := s.registrationOpen(r, c)
			if oerr != nil {
				startggError(w, oerr)
				return
			}
			if !open {
				writeError(w, http.StatusForbidden, "Registration for this tournament is closed. Ask a TO at the venue to add you.")
				return
			}
		}
		p, err = register(r, s.Auth.PollClient(), id.UserID, body.EventIDs)
		if err != nil && startgg.KindOf(err) != startgg.KindNetwork {
			log.Printf("join: the TO's login cannot register %s either: %v", id.Name, err)
			writeError(w, http.StatusBadGateway, "start.gg refused to sign you up, even with the organizer's login ("+err.Error()+"). Ask a TO to add you.")
			return
		}
	}
	if err != nil {
		startggError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entrants": s.registered(r, id.Name, p, body.EventIDs)})
}

// registrationOpen asks start.gg whether the tournament takes sign-ups now.
func (s *Server) registrationOpen(r *http.Request, c *startgg.Client) (bool, error) {
	if c == nil {
		c = s.Auth.PollClient()
	}
	slug := s.Poller.Snapshot().Config.TournamentSlug
	resp, err := startgg.RegistrationOpen(startgg.WithPriority(r.Context(), startgg.PriorityInteractive), c, slug)
	if err != nil {
		return false, err
	}
	t := resp.Tournament
	if t == nil || t.IsRegistrationOpen == nil || !*t.IsRegistrationOpen {
		return false, nil
	}
	now := time.Now().Unix()
	for _, end := range []*int64{t.RegistrationClosesAt, t.EventRegistrationClosesAt} {
		if end != nil && *end > 0 && *end < now {
			return false, nil
		}
	}
	return true, nil
}

// profileSlug turns "https://www.start.gg/user/abc123/details" into "user/abc123".
var profileRe = regexp.MustCompile(`(?:^|/)user/([0-9a-zA-Z]+)`)

func profileSlug(s string) string {
	if m := profileRe.FindStringSubmatch(strings.TrimSpace(s)); m != nil {
		return "user/" + m[1]
	}
	return ""
}

func (s *Server) searchPlayers(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit < 1 || limit > 50 {
		limit = 20
	}
	writeJSON(w, http.StatusOK, s.Poller.SearchPlayers(r.Context(), r.URL.Query().Get("q"), limit))
}

func (s *Server) lookupPlayer(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Profile string `json:"profile"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	slug := profileSlug(body.Profile)
	if slug == "" {
		writeError(w, http.StatusBadRequest, "paste a profile link like start.gg/user/abc123")
		return
	}
	c, ok := s.client(w, r)
	if !ok {
		return
	}
	resp, err := startgg.UserBySlug(startgg.WithPriority(r.Context(), startgg.PriorityInteractive), c, &slug)
	if err != nil {
		startggError(w, err)
		return
	}
	u := resp.User
	if u == nil || u.Id == nil {
		writeError(w, http.StatusNotFound, "no start.gg user with that link")
		return
	}
	pl := syncer.Player{UserID: string(*u.Id), Slug: deref(u.Slug)}
	if u.Player != nil {
		pl.GamerTag, pl.Prefix = deref(u.Player.GamerTag), deref(u.Player.Prefix)
	}
	writeJSON(w, http.StatusOK, pl)
}

// registerPlayer: the TO signs up someone else (known player or profile link).
func (s *Server) registerPlayer(w http.ResponseWriter, r *http.Request) {
	var body struct {
		UserID   string   `json:"userId"`
		EventIDs []string `json:"eventIds"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.UserID == "" {
		writeError(w, http.StatusBadRequest, "need userId and eventIds")
		return
	}
	if err := s.joinable(body.EventIDs); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	c, ok := s.client(w, r)
	if !ok {
		return
	}
	p, err := register(r, c, body.UserID, body.EventIDs)
	if err != nil {
		startggError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entrants": s.registered(r, identityOf(r).Name, p, body.EventIDs)})
}
