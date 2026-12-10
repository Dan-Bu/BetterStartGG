package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Dan-Bu/BetterStartGG/internal/schedule"
	"github.com/Dan-Bu/BetterStartGG/internal/seeding"
	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
)

// TO changes to the event structure: seeding and stations. Unlike results
// these are not queued: they need start.gg to be reachable.

func (s *Server) client(w http.ResponseWriter, r *http.Request) (*startgg.Client, bool) {
	c, err := s.Auth.ClientFor(r.Context(), identityOf(r).Session)
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return nil, false
	}
	return c, true
}

// startggError answers with a message the TO can act on.
func startggError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, seeding.ErrStarted):
		writeError(w, http.StatusConflict, err.Error())
	case startgg.KindOf(err) == startgg.KindNetwork:
		writeError(w, http.StatusBadGateway, "start.gg is unreachable; this needs internet")
	case startgg.KindOf(err) == startgg.KindAuth:
		writeError(w, http.StatusForbidden, "start.gg refused your login for this: "+err.Error())
	default:
		writeError(w, http.StatusBadGateway, err.Error())
	}
}

func (s *Server) phaseSeeds(w http.ResponseWriter, r *http.Request) {
	c, ok := s.client(w, r)
	if !ok {
		return
	}
	ps, err := s.Seeding.Seeds(r.Context(), c, r.PathValue("id"))
	if err != nil {
		startggError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ps)
}

func (s *Server) phaseSeeding(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Order []string `json:"order"` // seed IDs, seed 1 first
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	c, ok := s.client(w, r)
	if !ok {
		return
	}
	if err := s.Seeding.Reorder(r.Context(), c, r.PathValue("id"), body.Order); err != nil {
		startggError(w, err)
		return
	}
	id := identityOf(r)
	_ = s.Store.Audit(r.Context(), id.Name, r.RemoteAddr, "seeding", map[string]any{"phaseId": r.PathValue("id"), "seeds": len(body.Order)})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) phaseSwap(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Seed1 string `json:"seed1"`
		Seed2 string `json:"seed2"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Seed1 == "" || body.Seed2 == "" {
		writeError(w, http.StatusBadRequest, "need seed1 and seed2")
		return
	}
	c, ok := s.client(w, r)
	if !ok {
		return
	}
	if err := s.Seeding.Swap(r.Context(), c, r.PathValue("id"), body.Seed1, body.Seed2); err != nil {
		startggError(w, err)
		return
	}
	id := identityOf(r)
	_ = s.Store.Audit(r.Context(), id.Name, r.RemoteAddr, "swap-seeds", map[string]any{"phaseId": r.PathValue("id"), "seeds": []string{body.Seed1, body.Seed2}})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) addStation(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Number int `json:"number"`
		// EventID gives the new station to one event ("": shared).
		EventID string `json:"eventId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Number < 1 || body.Number > 999 {
		writeError(w, http.StatusBadRequest, "need a station number 1-999")
		return
	}
	ov := s.Poller.Snapshot().Overview
	if ov == nil || ov.Id == nil {
		writeError(w, http.StatusConflict, "no tournament selected")
		return
	}
	c, ok := s.client(w, r)
	if !ok {
		return
	}
	tid := *ov.Id
	ctx := startgg.WithPriority(r.Context(), startgg.PriorityMutation)
	res, err := startgg.UpsertStation(ctx, c, nil, &tid, body.Number)
	if err != nil {
		startggError(w, err)
		return
	}
	if body.EventID != "" && s.Schedule != nil && res.UpsertStation != nil && res.UpsertStation.Id != nil {
		_ = s.Schedule.SetStationEvent(r.Context(), string(*res.UpsertStation.Id), body.EventID)
	}
	_ = s.Store.Audit(r.Context(), identityOf(r).Name, r.RemoteAddr, "add-station", map[string]any{"number": body.Number})
	s.reloadOverview(w, r)
}

func (s *Server) deleteStation(w http.ResponseWriter, r *http.Request) {
	c, ok := s.client(w, r)
	if !ok {
		return
	}
	ctx := startgg.WithPriority(r.Context(), startgg.PriorityMutation)
	if _, err := startgg.DeleteStation(ctx, c, startgg.ID(r.PathValue("id"))); err != nil {
		startggError(w, err)
		return
	}
	_ = s.Store.Audit(r.Context(), identityOf(r).Name, r.RemoteAddr, "delete-station", map[string]any{"stationId": r.PathValue("id")})
	s.reloadOverview(w, r)
}

func (s *Server) reloadOverview(w http.ResponseWriter, r *http.Request) {
	if err := s.Poller.ReloadOverview(startgg.WithPriority(r.Context(), startgg.PriorityInteractive)); err != nil {
		startggError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.Poller.Snapshot())
}

// ---------------------------------------------------------------- schedule

func (s *Server) scheduleState() schedule.State {
	if s.Schedule == nil {
		return schedule.State{}
	}
	return s.Schedule.State()
}

func (s *Server) scheduleGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.scheduleState())
}

// stationEvent gives a station to one event; eventId "" shares it.
func (s *Server) stationEvent(w http.ResponseWriter, r *http.Request) {
	var body struct {
		EventID string `json:"eventId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if s.Schedule == nil {
		writeError(w, http.StatusServiceUnavailable, "scheduling unavailable")
		return
	}
	if err := s.Schedule.SetStationEvent(r.Context(), r.PathValue("id"), body.EventID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.Schedule.State())
}

// eventAuto switches automatic mode for an event.
func (s *Server) eventAuto(w http.ResponseWriter, r *http.Request) {
	var body struct {
		On bool `json:"on"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if s.Schedule == nil {
		writeError(w, http.StatusServiceUnavailable, "scheduling unavailable")
		return
	}
	if err := s.Schedule.SetAuto(r.Context(), r.PathValue("id"), body.On, actor(r)); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.Schedule.State())
}

// scheduleRelease lets automatic mode call a set the TO held back.
func (s *Server) scheduleRelease(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Key string `json:"key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Key == "" {
		writeError(w, http.StatusBadRequest, "need key")
		return
	}
	if s.Schedule != nil {
		s.Schedule.Release(r.Context(), body.Key)
	}
	writeJSON(w, http.StatusOK, s.scheduleState())
}
