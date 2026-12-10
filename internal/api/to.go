package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/Dan-Bu/BetterStartGG/internal/actions"
	"github.com/Dan-Bu/BetterStartGG/internal/auth"
	"github.com/Dan-Bu/BetterStartGG/internal/public"
	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
	"github.com/Dan-Bu/BetterStartGG/internal/store"
	"github.com/Dan-Bu/BetterStartGG/internal/syncer"
)

type identityKey struct{}

func identityOf(r *http.Request) auth.Identity {
	id, _ := r.Context().Value(identityKey{}).(auth.Identity)
	return id
}

// loggedIn requires any start.gg login (players: ladder, joining events).
func (s *Server) loggedIn(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := s.identify(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "log in with start.gg first")
			return
		}
		h(w, r.WithContext(context.WithValue(r.Context(), identityKey{}, id)))
	})
}

// toOnly requires a logged-in TO (or the developer token on the laptop).
func (s *Server) toOnly(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := s.identify(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "log in with start.gg first")
			return
		}
		if !id.IsTO {
			writeError(w, http.StatusForbidden, "only tournament organizers can do this")
			return
		}
		h(w, r.WithContext(context.WithValue(r.Context(), identityKey{}, id)))
	})
}

// toOrLocal allows the laptop running the server (first-run setup) and TOs.
func (s *Server) toOrLocal(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isLoopback(r) {
			h(w, r)
			return
		}
		s.toOnly(h).ServeHTTP(w, r)
	})
}

// identify is Auth.Identify, but requests through the internet tunnel never
// act as TO (TO tools stay on the venue network).
func (s *Server) identify(r *http.Request) (auth.Identity, bool) {
	id, ok := s.Auth.Identify(r)
	if ok && public.Is(r) {
		if id.Dev {
			return auth.Identity{}, false
		}
		id.IsTO = false
	}
	return id, ok
}

// me tells the UI who is logged in on this device.
func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	id, ok := s.identify(r)
	loggedIn := ok && !id.Dev
	entrants := []syncer.Entrant{}
	if loggedIn {
		if es := s.Poller.EntrantsOfUser(id.UserID); len(es) > 0 {
			entrants = es
		}
		if s.missingFromOpenEvent(entrants) {
			s.Poller.RefreshRosterSoon() // maybe just registered on start.gg
		}
	}
	writeJSON(w, http.StatusOK, struct {
		LoggedIn        bool `json:"loggedIn"` // start.gg login on this device (not the dev token)
		LoginConfigured bool `json:"loginConfigured"`
		IsLocal         bool `json:"isLocal"`
		auth.Identity
		// Entrants this user plays as in the selected events.
		Entrants []syncer.Entrant `json:"entrants"`
	}{loggedIn, s.Auth.Configured(r.Context()), isLoopback(r), id, entrants})
}

// missingFromOpenEvent: the player is not (yet) in a selected event that has
// not started, so they may be registering right now.
func (s *Server) missingFromOpenEvent(mine []syncer.Entrant) bool {
	in := map[string]bool{}
	for _, e := range mine {
		in[e.EventID] = true
	}
	snap := s.Poller.Snapshot()
	if snap.Overview == nil {
		return false
	}
	for _, id := range snap.Config.EventIDs {
		for _, e := range snap.Overview.Events {
			if e != nil && e.Id != nil && string(*e.Id) == id && !in[id] &&
				(e.State == nil || *e.State == startgg.ActivityStateCreated) {
				return true
			}
		}
	}
	return false
}

func (s *Server) oauthGet(w http.ResponseWriter, r *http.Request) {
	c := s.Auth.Credentials(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"configured":  c.ClientID != "" && c.ClientSecret != "",
		"clientId":    c.ClientID,
		"redirectUri": auth.RedirectURI,
	})
}

func (s *Server) oauthSet(w http.ResponseWriter, r *http.Request) {
	var c auth.Credentials
	if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if err := s.Auth.SetCredentials(r.Context(), c); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.oauthGet(w, r)
}

func actor(r *http.Request) actions.Actor {
	id := identityOf(r)
	return actions.Actor{Session: id.Session, Name: id.Name, Device: r.RemoteAddr}
}

func (s *Server) doAction(w http.ResponseWriter, r *http.Request) {
	var req actions.Request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	it, err := s.Actions.Do(r.Context(), actor(r), req)
	if err == nil && s.Schedule != nil {
		key := req.GroupID + "|" + req.Identifier
		switch req.Kind {
		case actions.KindUncall:
			// The TO took it back: automatic mode must not call it again.
			s.Schedule.Hold(key)
		case actions.KindCall, actions.KindStart:
			s.Schedule.Release(r.Context(), key)
		}
	}
	if errors.Is(err, actions.ErrInvalid) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, it)
}

func (s *Server) outbox(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Actions.Snapshot(r.Context()))
}

func (s *Server) resolve(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad id")
		return
	}
	var body struct {
		Keep bool `json:"keep"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	err = s.Actions.Resolve(r.Context(), actor(r), id, body.Keep)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "no such action")
	case errors.Is(err, actions.ErrInvalid):
		writeError(w, http.StatusConflict, err.Error())
	case err != nil:
		writeError(w, http.StatusInternalServerError, err.Error())
	default:
		writeJSON(w, http.StatusOK, s.Actions.Snapshot(r.Context()))
	}
}

func (s *Server) audit(w http.ResponseWriter, r *http.Request) {
	entries, err := s.Store.ListAudit(r.Context(), 200)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if entries == nil {
		entries = []store.AuditEntry{}
	}
	writeJSON(w, http.StatusOK, entries)
}
