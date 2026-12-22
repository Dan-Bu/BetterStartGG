// Package api serves the REST/SSE API and the embedded UI to all devices
// on the venue network.
package api

import (
	"context"
	"encoding/json"
	"io/fs"
	"net"
	"net/http"
	"path"
	"strings"
	"sync/atomic"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"github.com/Dan-Bu/BetterStartGG/internal/actions"
	"github.com/Dan-Bu/BetterStartGG/internal/auth"
	"github.com/Dan-Bu/BetterStartGG/internal/ladder"
	"github.com/Dan-Bu/BetterStartGG/internal/live"
	"github.com/Dan-Bu/BetterStartGG/internal/public"
	"github.com/Dan-Bu/BetterStartGG/internal/schedule"
	"github.com/Dan-Bu/BetterStartGG/internal/seeding"
	"github.com/Dan-Bu/BetterStartGG/internal/store"
	"github.com/Dan-Bu/BetterStartGG/internal/syncer"
	"github.com/Dan-Bu/BetterStartGG/internal/tunnel"
)

// Info describes the running instance (shown on the TO screen as QR codes).
type Info struct {
	Version string   `json:"version"`
	LANURLs []string `json:"lanUrls"`
}

// Deps are the services the API exposes.
type Deps struct {
	Info    Info
	UI      fs.FS
	UIBuilt bool
	Store   *store.Store
	Hub     *live.Hub
	Poller  *syncer.Poller
	Auth    *auth.Service
	Actions *actions.Service
	// Schedule orders ready sets and runs automatic mode (may be nil in tests).
	Schedule *schedule.Service
	Seeding  *seeding.Service
	Ladder   *ladder.Service
	Tunnel   *tunnel.Manager
	// BaseCtx lives as long as the app (the tunnel runs within it).
	BaseCtx context.Context
}

// Server wires HTTP routes.
type Server struct {
	Deps
	mux *http.ServeMux

	publicMux *http.ServeMux
	limiter   *limiter
	longPolls atomic.Int64 // long-polls held open for tunnel clients
}

// New returns the HTTP handler.
func New(d Deps) *Server {
	s := &Server{Deps: d, mux: http.NewServeMux()}
	s.mux.HandleFunc("GET /api/health", s.health)
	s.mux.HandleFunc("GET /api/info", s.infoHandler)
	s.mux.HandleFunc("GET /api/qr", s.qr)
	s.mux.HandleFunc("GET /api/status", s.status)
	s.mux.HandleFunc("GET /api/tournament", s.tournament)
	s.mux.HandleFunc("GET /api/groups/{id}/sets", s.groupSets)
	s.mux.HandleFunc("GET /api/stream", s.stream)
	// Login (start.gg OAuth via the GitHub Pages relay).
	s.mux.HandleFunc("GET /auth/login", d.Auth.Login)
	s.mux.HandleFunc("GET /auth/callback", d.Auth.Callback)
	s.mux.HandleFunc("POST /auth/logout", d.Auth.Logout)
	s.mux.HandleFunc("POST /auth/finish", d.Auth.Finish) // login that came back in another browser
	s.mux.HandleFunc("GET /api/me", s.me)
	// Setup: the laptop itself, or a logged-in TO.
	s.mux.Handle("GET /api/setup/tournaments", s.toOrLocal(s.setupTournaments))
	s.mux.Handle("POST /api/setup/lookup", s.toOrLocal(s.setupLookup))
	s.mux.Handle("POST /api/setup", s.toOrLocal(s.setup))
	// The OAuth app secret is only ever entered on the laptop.
	s.mux.Handle("GET /api/setup/oauth", localOnly(http.HandlerFunc(s.oauthGet)))
	s.mux.Handle("POST /api/setup/oauth", localOnly(http.HandlerFunc(s.oauthSet)))
	// Actions, sent to start.gg through the outbox. TOs only; players go
	// through /api/claims below.
	s.mux.Handle("POST /api/actions", s.toOnly(s.doAction))
	// Player reports: one player reports, the opponent or a TO confirms.
	s.mux.HandleFunc("GET /api/claims", s.claims)
	s.mux.Handle("POST /api/claims", s.loggedIn(s.claim))
	s.mux.Handle("POST /api/claims/confirm", s.loggedIn(s.claimConfirm))
	s.mux.Handle("GET /api/outbox", s.toOnly(s.outbox))
	s.mux.Handle("POST /api/outbox/{id}/resolve", s.toOnly(s.resolve))
	s.mux.Handle("GET /api/audit", s.toOnly(s.audit))
	// Seeding and stations (need internet; not queued).
	s.mux.Handle("GET /api/phases/{id}/seeds", s.toOnly(s.phaseSeeds))
	s.mux.Handle("POST /api/phases/{id}/seeding", s.toOnly(s.phaseSeeding))
	s.mux.Handle("POST /api/phases/{id}/swap", s.toOnly(s.phaseSwap))
	s.mux.Handle("POST /api/stations", s.toOnly(s.addStation))
	s.mux.Handle("DELETE /api/stations/{id}", s.toOnly(s.deleteStation))
	// Which event uses which station; automatic mode per event.
	s.mux.Handle("GET /api/schedule", s.toOnly(s.scheduleGet))
	s.mux.Handle("PUT /api/stations/{id}/event", s.toOnly(s.stationEvent))
	s.mux.Handle("PUT /api/events/{id}/auto", s.toOnly(s.eventAuto))
	s.mux.Handle("POST /api/schedule/release", s.toOnly(s.scheduleRelease))
	// New tournament / event helpers (start.gg creates them; we set them up).
	s.mux.Handle("POST /api/setup/phases", s.toOnly(s.setupPhases))
	// Start brackets, register players.
	s.mux.Handle("POST /api/groups/{id}/start", s.toOnly(s.startGroup))
	s.mux.Handle("POST /api/join", s.loggedIn(s.join))
	s.mux.Handle("GET /api/players/search", s.toOnly(s.searchPlayers))
	s.mux.Handle("POST /api/players/lookup", s.toOnly(s.lookupPlayer))
	s.mux.Handle("POST /api/players/register", s.toOnly(s.registerPlayer))
	// Long-polling replacement for /api/stream (the tunnel does not pass SSE).
	s.mux.HandleFunc("GET /api/updates", s.updates)
	// Internet access for players (Cloudflare quick tunnel).
	s.mux.Handle("GET /api/tunnel", s.toOrLocal(s.tunnelGet))
	s.mux.Handle("POST /api/tunnel", s.toOrLocal(s.tunnelSet))
	// Ladder: players queue and report; TOs manage.
	s.mux.HandleFunc("GET /api/ladder", s.ladderState)
	s.mux.Handle("POST /api/ladder/{id}/queue", s.loggedIn(s.ladderJoin))
	s.mux.Handle("DELETE /api/ladder/queue", s.loggedIn(s.ladderLeave))
	s.mux.Handle("POST /api/ladder/matches/{id}/accept", s.loggedIn(s.ladderAccept))
	s.mux.Handle("POST /api/ladder/matches/{id}/report", s.loggedIn(s.ladderReport))
	s.mux.Handle("POST /api/ladder/matches/{id}/confirm", s.loggedIn(s.ladderConfirm))
	s.mux.Handle("POST /api/ladder/matches/{id}/resolve", s.toOnly(s.ladderResolve))
	s.mux.Handle("POST /api/ladder/matches/{id}/undo", s.toOnly(s.ladderUndo))
	s.mux.Handle("POST /api/ladders/{id}/reset", s.toOnly(s.ladderReset))
	s.mux.Handle("POST /api/ladders", s.toOnly(s.ladderCreate))
	s.mux.Handle("PUT /api/ladders/{id}", s.toOnly(s.ladderUpdate))
	s.mux.Handle("DELETE /api/ladders/{id}", s.toOnly(s.ladderArchive))
	s.mux.Handle("POST /api/ladders/{id}/finish-event", s.toOnly(s.ladderFinishEvent))
	s.mux.Handle("POST /api/ladders/{id}/end-season", s.toOnly(s.ladderEndSeason))
	s.mux.Handle("POST /api/ladder-seasons", s.toOnly(s.ladderSeasonCreate))
	s.mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not found")
	})
	s.mux.HandleFunc("/", s.spa)
	s.initPublic()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	// Cross-site form posts: cookies are SameSite=Lax already; also refuse
	// state changes whose Origin is another site.
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		own := "http://" + r.Host
		if public.Is(r) {
			own = s.publicURL()
		}
		// With Referrer-Policy no-referrer, browsers send "Origin: null" on
		// plain form posts (the login confirmation page); the browser's own
		// Sec-Fetch-Site still tells same-origin from cross-site.
		o := r.Header.Get("Origin")
		sameSite := o == "" || o == own || (o == "null" && r.Header.Get("Sec-Fetch-Site") == "same-origin")
		if !sameSite {
			writeError(w, http.StatusForbidden, "cross-site request refused")
			return
		}
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "version": s.Info.Version})
}

func (s *Server) infoHandler(w http.ResponseWriter, r *http.Request) {
	info := struct {
		Info
		IsLocal   bool   `json:"isLocal"`             // request comes from the laptop running the server
		IsPublic  bool   `json:"isPublic"`            // request came through the internet tunnel
		PublicURL string `json:"publicUrl,omitempty"` // tunnel URL while it runs
	}{s.Info, isLoopback(r), public.Is(r), s.publicURL()}
	writeJSON(w, http.StatusOK, info)
}

// qr renders a QR code PNG for one of this server's URLs.
func (s *Server) qr(w http.ResponseWriter, r *http.Request) {
	text := r.URL.Query().Get("text")
	if !(strings.HasPrefix(text, "http://") || strings.HasPrefix(text, "https://")) || len(text) > 200 {
		writeError(w, http.StatusBadRequest, "text must be an http(s):// URL")
		return
	}
	png, err := qrcode.Encode(text, qrcode.Medium, 320)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write(png)
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Poller.Status())
}

func (s *Server) tournament(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Poller.Snapshot())
}

func (s *Server) groupSets(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Store.GroupSets(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	sets := make([]json.RawMessage, 0, len(rows))
	for _, row := range rows {
		sets = append(sets, row.Data)
	}
	writeJSON(w, http.StatusOK, syncer.SetsEvent{GroupID: r.PathValue("id"), Sets: sets})
}

// stream is the Server-Sent Events feed: "status", "tournament", "sets".
func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	msgs, cancel := s.Hub.Subscribe()
	defer cancel()
	// An open stream means the player's ladder page is still there.
	var userID string
	if id, ok := s.identify(r); ok && !id.Dev {
		userID = id.UserID
	}
	s.touch(userID)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	// Initial state so a (re)connecting device is current immediately.
	writeEvent(w, "status", s.Poller.Status())
	writeEvent(w, "tournament", s.Poller.Snapshot())
	writeEvent(w, "outbox", s.Actions.Snapshot(r.Context()))
	writeEvent(w, "claims", s.Actions.Claims(r.Context()))
	writeEvent(w, "ladder", s.Ladder.State())
	writeEvent(w, "tunnel", s.Tunnel.Status())
	if s.Schedule != nil {
		writeEvent(w, "schedule", s.Schedule.State())
	}
	flusher.Flush()

	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg, ok := <-msgs:
			if !ok {
				return // too slow; the browser will reconnect
			}
			_, _ = w.Write(msg)
			flusher.Flush()
		case <-ping.C:
			s.touch(userID)
			// A real event (not a comment) so the page can tell a quiet
			// connection from a dead one (phones waking from sleep).
			_, _ = w.Write([]byte("event: ping\ndata: 0\n\n"))
			flusher.Flush()
		}
	}
}

func writeEvent(w http.ResponseWriter, typ string, v any) {
	data, _ := json.Marshal(v)
	_, _ = w.Write([]byte("event: " + typ + "\ndata: "))
	_, _ = w.Write(data)
	_, _ = w.Write([]byte("\n\n"))
}

func (s *Server) setupTournaments(w http.ResponseWriter, r *http.Request) {
	ts, err := s.Poller.MyTournaments(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ts)
}

func (s *Server) setupLookup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Tournament string `json:"tournament"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	ov, err := s.Poller.LoadTournament(r.Context(), req.Tournament)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

func (s *Server) setup(w http.ResponseWriter, r *http.Request) {
	var cfg syncer.Config
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if _, err := s.Poller.Configure(r.Context(), cfg); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	go s.Auth.RecheckTO(context.WithoutCancel(r.Context()))
	writeJSON(w, http.StatusOK, s.Poller.Snapshot())
}

// localOnly allows requests only from the machine running the server.
func localOnly(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopback(r) {
			writeError(w, http.StatusForbidden, "only allowed on the laptop running Callout")
			return
		}
		h.ServeHTTP(w, r)
	})
}

func isLoopback(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// spa serves static files, falling back to index.html for client-side routes.
func (s *Server) spa(w http.ResponseWriter, r *http.Request) {
	if !s.UIBuilt {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(placeholder))
		return
	}
	p := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if p != "" {
		if st, err := fs.Stat(s.UI, p); err == nil && !st.IsDir() {
			// Angular emits content-hashed file names; safe to cache long.
			if p != "index.html" {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			http.ServeFileFS(w, r, s.UI, p)
			return
		}
		// Missing asset (has an extension) → 404 instead of index.html.
		if path.Ext(p) != "" {
			http.NotFound(w, r)
			return
		}
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFileFS(w, r, s.UI, "index.html")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	if w.Header().Get("Cache-Control") == "" {
		w.Header().Set("Cache-Control", "no-store") // live data: never reuse an old answer
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

const placeholder = `<!DOCTYPE html><html><head><meta charset="utf-8"><title>Callout</title></head>
<body style="font:16px system-ui;background:#111;color:#eee;padding:2rem">
<h1>Callout</h1><p>Server running, but no UI was embedded in this build.
Run <code>node scripts/build.mjs</code> to build the UI into the binary.</p></body></html>`
