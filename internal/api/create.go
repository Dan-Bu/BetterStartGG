package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
)

// Creating events happens on start.gg (its API cannot); BetterStartGG then
// adds the phases from a template.

// PhaseSpec is one phase to create.
type PhaseSpec struct {
	Name        string `json:"name"`
	BracketType string `json:"bracketType"`
	GroupCount  int    `json:"groupCount"`
}

var bracketTypes = map[string]bool{
	"SINGLE_ELIMINATION": true, "DOUBLE_ELIMINATION": true, "ROUND_ROBIN": true, "SWISS": true,
}

func (s *Server) setupPhases(w http.ResponseWriter, r *http.Request) {
	var body struct {
		EventID string      `json:"eventId"`
		Phases  []PhaseSpec `json:"phases"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.EventID == "" || len(body.Phases) == 0 || len(body.Phases) > 10 {
		writeError(w, http.StatusBadRequest, "need eventId and 1-10 phases")
		return
	}
	for _, p := range body.Phases {
		if strings.TrimSpace(p.Name) == "" || !bracketTypes[p.BracketType] || p.GroupCount < 1 || p.GroupCount > 64 {
			writeError(w, http.StatusBadRequest, "each phase needs a name, a bracket type and 1-64 pools")
			return
		}
	}
	c, ok := s.client(w, r)
	if !ok {
		return
	}
	ctx := startgg.WithPriority(r.Context(), startgg.PriorityMutation)
	eid := startgg.ID(body.EventID)
	for _, p := range body.Phases {
		name, n, bt := p.Name, p.GroupCount, startgg.BracketType(p.BracketType)
		if _, err := startgg.UpsertPhase(ctx, c, nil, &eid, &name, &n, &bt); err != nil {
			startggError(w, err)
			return
		}
	}
	_ = s.Store.Audit(r.Context(), identityOf(r).Name, r.RemoteAddr, "add-phases", map[string]any{"eventId": body.EventID, "phases": body.Phases})
	s.reloadOverview(w, r)
}
