package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Dan-Bu/BetterStartGG/internal/actions"
)

// Player bracket reports (see actions.Claim): a player reports their own
// set; it goes to start.gg once the opponent or a TO confirms it.

func (s *Server) claims(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Actions.Claims(r.Context()))
}

// playerOf is the logged-in start.gg user with the entrants they play as.
func (s *Server) playerOf(w http.ResponseWriter, r *http.Request) (actions.Player, bool) {
	id := identityOf(r)
	if id.Dev || id.UserID == "" {
		writeError(w, http.StatusForbidden, "log in with your own start.gg account to report")
		return actions.Player{}, false
	}
	p := actions.Player{UserID: id.UserID, Tag: id.Name}
	for _, e := range s.Poller.EntrantsOfUser(id.UserID) {
		p.Entrants = append(p.Entrants, e.EntrantID)
	}
	return p, true
}

func claimError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, actions.ErrNotYours):
		writeError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, actions.ErrInvalid):
		writeError(w, http.StatusConflict, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func (s *Server) claim(w http.ResponseWriter, r *http.Request) {
	p, ok := s.playerOf(w, r)
	if !ok {
		return
	}
	var body struct {
		GroupID    string                 `json:"groupId"`
		Identifier string                 `json:"identifier"`
		Report     *actions.ReportPayload `json:"report"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Report == nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	res, err := s.Actions.Claim(r.Context(), actor(r), p, body.GroupID, body.Identifier, *body.Report)
	if err != nil {
		claimError(w, err)
		return
	}
	if res == actions.ClaimDispute {
		s.Hub.Publish("notice", map[string]string{"text": p.Tag + " disputes a reported result. Check the TO dashboard."})
	}
	writeJSON(w, http.StatusOK, map[string]string{"result": res})
}

func (s *Server) claimConfirm(w http.ResponseWriter, r *http.Request) {
	var body struct {
		GroupID    string `json:"groupId"`
		Identifier string `json:"identifier"`
		OK         bool   `json:"ok"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	var who *actions.Player
	if !identityOf(r).IsTO {
		p, ok := s.playerOf(w, r)
		if !ok {
			return
		}
		who = &p
	}
	if err := s.Actions.ConfirmClaim(r.Context(), actor(r), who, body.GroupID, body.Identifier, body.OK); err != nil {
		claimError(w, err)
		return
	}
	if who != nil && !body.OK {
		s.Hub.Publish("notice", map[string]string{"text": who.Tag + " disputes a reported result. Check the TO dashboard."})
	}
	w.WriteHeader(http.StatusNoContent)
}
