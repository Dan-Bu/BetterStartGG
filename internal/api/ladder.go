package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/Dan-Bu/BetterStartGG/internal/ladder"
)

func ladderError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ladder.ErrNotFound):
		writeError(w, http.StatusNotFound, "no such ladder or match")
	case errors.Is(err, ladder.ErrInvalid):
		msg := err.Error()
		if len(msg) > len("invalid: ") {
			msg = msg[len("invalid: "):]
		}
		writeError(w, http.StatusConflict, msg)
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad id")
		return 0, false
	}
	return id, true
}

// player is the logged-in start.gg user (not the developer token).
func (s *Server) player(w http.ResponseWriter, r *http.Request) (ladder.Who, bool) {
	id := identityOf(r)
	if id.Dev || id.UserID == "" {
		writeError(w, http.StatusForbidden, "log in with your own start.gg account to play")
		return ladder.Who{}, false
	}
	s.touch(id.UserID)
	return ladder.Who{UserID: id.UserID, Tag: id.Name}, true
}

func (s *Server) ladderState(w http.ResponseWriter, r *http.Request) {
	if id, ok := s.identify(r); ok && !id.Dev {
		s.touch(id.UserID)
	}
	writeJSON(w, http.StatusOK, s.Ladder.State())
}

func (s *Server) ladderJoin(w http.ResponseWriter, r *http.Request) {
	who, ok := s.player(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.Ladder.Join(r.Context(), who, id); err != nil {
		ladderError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.Ladder.State())
}

func (s *Server) ladderLeave(w http.ResponseWriter, r *http.Request) {
	who, ok := s.player(w, r)
	if !ok {
		return
	}
	s.Ladder.Leave(who.UserID)
	writeJSON(w, http.StatusOK, s.Ladder.State())
}

func (s *Server) ladderAccept(w http.ResponseWriter, r *http.Request) {
	who, ok := s.player(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Accept bool `json:"accept"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if err := s.Ladder.Accept(r.Context(), who.UserID, id, body.Accept); err != nil {
		ladderError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.Ladder.State())
}

func (s *Server) ladderReport(w http.ResponseWriter, r *http.Request) {
	who, ok := s.player(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Mine   int `json:"mine"`
		Theirs int `json:"theirs"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if err := s.Ladder.Report(r.Context(), who.UserID, id, body.Mine, body.Theirs); err != nil {
		ladderError(w, err)
		return
	}
	_ = s.Store.Audit(r.Context(), who.Tag, r.RemoteAddr, "ladder-report",
		map[string]any{"match": id, "mine": body.Mine, "theirs": body.Theirs})
	writeJSON(w, http.StatusOK, s.Ladder.State())
}

func (s *Server) ladderConfirm(w http.ResponseWriter, r *http.Request) {
	who, ok := s.player(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		OK bool `json:"ok"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if err := s.Ladder.Confirm(r.Context(), who.UserID, id, body.OK); err != nil {
		ladderError(w, err)
		return
	}
	if !body.OK {
		_ = s.Store.Audit(r.Context(), who.Tag, r.RemoteAddr, "ladder-dispute", map[string]any{"match": id})
		s.Hub.Publish("notice", map[string]string{"text": who.Tag + " disputed a ladder result. Check the ladder page."})
	}
	writeJSON(w, http.StatusOK, s.Ladder.State())
}

// ---------------------------------------------------------------- TO

func (s *Server) ladderResolve(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Score  *[2]int `json:"score"` // games of player 1 and 2
		Cancel bool    `json:"cancel"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if !body.Cancel && body.Score == nil {
		writeError(w, http.StatusBadRequest, "give a score or cancel")
		return
	}
	score := body.Score
	if body.Cancel {
		score = nil
	}
	by := identityOf(r).Name
	if err := s.Ladder.Resolve(r.Context(), id, score, by); err != nil {
		ladderError(w, err)
		return
	}
	_ = s.Store.Audit(r.Context(), by, r.RemoteAddr, "ladder-resolve", map[string]any{"match": id, "score": score})
	writeJSON(w, http.StatusOK, s.Ladder.State())
}

// ladderUndo takes a counted result back; later matches are recalculated.
func (s *Server) ladderUndo(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	by := identityOf(r).Name
	if err := s.Ladder.UndoMatch(r.Context(), id, by); err != nil {
		ladderError(w, err)
		return
	}
	_ = s.Store.Audit(r.Context(), by, r.RemoteAddr, "ladder-undo", map[string]any{"match": id})
	writeJSON(w, http.StatusOK, s.Ladder.State())
}

// ladderReset starts a ladder's current event (or season) over.
func (s *Server) ladderReset(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	by := identityOf(r).Name
	if err := s.Ladder.ResetLadder(r.Context(), id, by); err != nil {
		ladderError(w, err)
		return
	}
	_ = s.Store.Audit(r.Context(), by, r.RemoteAddr, "ladder-reset", map[string]any{"ladder": id})
	writeJSON(w, http.StatusOK, s.Ladder.State())
}

func (s *Server) ladderInput(w http.ResponseWriter, r *http.Request) (ladder.LadderInput, bool) {
	var in ladder.LadderInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return in, false
	}
	return in, true
}

func (s *Server) ladderCreate(w http.ResponseWriter, r *http.Request) {
	in, ok := s.ladderInput(w, r)
	if !ok {
		return
	}
	l, err := s.Ladder.CreateLadder(r.Context(), in)
	if err != nil {
		ladderError(w, err)
		return
	}
	_ = s.Store.Audit(r.Context(), identityOf(r).Name, r.RemoteAddr, "ladder-create", map[string]any{"ladder": l.Name})
	writeJSON(w, http.StatusOK, l)
}

func (s *Server) ladderUpdate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	in, ok := s.ladderInput(w, r)
	if !ok {
		return
	}
	l, err := s.Ladder.UpdateLadder(r.Context(), id, in)
	if err != nil {
		ladderError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, l)
}

func (s *Server) ladderArchive(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.Ladder.ArchiveLadder(r.Context(), id); err != nil {
		ladderError(w, err)
		return
	}
	_ = s.Store.Audit(r.Context(), identityOf(r).Name, r.RemoteAddr, "ladder-archive", map[string]any{"ladder": id})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) ladderFinishEvent(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Scope string `json:"scope"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	rows, err := s.Ladder.FinishEvent(r.Context(), id, body.Scope)
	if err != nil {
		ladderError(w, err)
		return
	}
	_ = s.Store.Audit(r.Context(), identityOf(r).Name, r.RemoteAddr, "ladder-finish-event", map[string]any{"ladder": id, "players": len(rows)})
	writeJSON(w, http.StatusOK, s.Ladder.State())
}

func (s *Server) ladderEndSeason(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	l, err := s.Ladder.EndSeason(r.Context(), id)
	if err != nil {
		ladderError(w, err)
		return
	}
	_ = s.Store.Audit(r.Context(), identityOf(r).Name, r.RemoteAddr, "ladder-end-season", map[string]any{"ladder": id, "season": l.Season})
	writeJSON(w, http.StatusOK, s.Ladder.State())
}

// ladderSeasonCreate adds a named season that season_events ladders book
// their events into.
func (s *Server) ladderSeasonCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	x, err := s.Ladder.CreateSeason(r.Context(), body.Name)
	if err != nil {
		ladderError(w, err)
		return
	}
	_ = s.Store.Audit(r.Context(), identityOf(r).Name, r.RemoteAddr, "ladder-season-create", map[string]any{"season": x.Name})
	writeJSON(w, http.StatusOK, x)
}
