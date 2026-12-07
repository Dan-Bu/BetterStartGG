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
	"github.com/Dan-Bu/BetterStartGG/internal/store"
	"github.com/Dan-Bu/BetterStartGG/internal/syncer"
)

type identityKey struct{}

func identityOf(r *http.Request) auth.Identity {
	id, _ := r.Context().Value(identityKey{}).(auth.Identity)
	return id
}

// loggedIn requires any start.gg login (players report their own sets).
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
		} else {
			s.Poller.RefreshRosterSoon() // maybe registered late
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
	if id := identityOf(r); !id.IsTO {
		// Players may only report sets they play in.
		if req.Kind != actions.KindReport || (req.Report != nil && req.Report.Force) {
			writeError(w, http.StatusForbidden, "players can only report results")
			return
		}
		var mine []string
		for _, e := range s.Poller.EntrantsOfUser(id.UserID) {
			mine = append(mine, e.EntrantID)
		}
		if !s.Actions.Involves(r.Context(), req.GroupID, req.Identifier, mine) {
			writeError(w, http.StatusForbidden, "you can only report your own sets")
			return
		}
	}
	it, err := s.Actions.Do(r.Context(), actor(r), req)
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
