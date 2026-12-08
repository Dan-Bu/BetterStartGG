// Package auth logs devices in with start.gg (OAuth 2, per device).
//
// start.gg only redirects to a registered URL, so the registered redirect is
// a static relay page on GitHub Pages (docs/callback.html). The server packs
// its own LAN origin into the signed OAuth state; the relay forwards the
// browser back here, where the code is exchanged with the client secret.
// Tokens stay in the server's database; browsers only get an opaque cookie.
package auth

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Dan-Bu/BetterStartGG/internal/public"
	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
	"github.com/Dan-Bu/BetterStartGG/internal/store"
)

// start.gg OAuth endpoints and the relay registered as redirect URI.
const (
	AuthorizeURL = "https://start.gg/oauth/authorize"
	TokenURL     = "https://api.start.gg/oauth/access_token"
	RefreshURL   = "https://api.start.gg/oauth/refresh"
	RedirectURI  = "https://dan-bu.github.io/BetterStartGG/callback.html"

	ScopesTO     = "user.identity tournament.manager tournament.reporter"
	ScopesPlayer = "user.identity tournament.reporter"

	SessionCookie = "bsg_session"
	nonceCookie   = "bsg_oauth"

	// DevSession marks actions done with the developer token.
	DevSession = "dev"

	settingCreds  = "oauth.credentials"
	settingKey    = "oauth.statekey"
	sessionMaxAge = 30 * 24 * time.Hour
)

// Credentials of the start.gg OAuth application.
type Credentials struct {
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
}

// Identity is who sent a request.
type Identity struct {
	Session string `json:"-"` // session hash, or DevSession
	UserID  string `json:"userId"`
	Name    string `json:"name"`
	IsTO    bool   `json:"isTO"`
	Dev     bool   `json:"dev"` // developer token on the laptop, no login
}

// Options configures the service.
type Options struct {
	DevToken string      // STARTGG_TOKEN, development only
	EnvCreds Credentials // from the environment; settings take precedence
	// TournamentSlug returns the configured tournament ("" before setup).
	TournamentSlug func() string
	// OnTOLogin runs after a TO logged in (wake the poller).
	OnTOLogin func()
	// PublicURL returns the internet tunnel's URL while it runs ("" otherwise).
	// Logins through the tunnel come back there, never to a Host header.
	PublicURL func() string

	// For tests.
	HTTPClient  *http.Client
	TokenURL    string
	RefreshURL  string
	APIEndpoint string
}

// Service handles logins, sessions and per-user start.gg clients.
type Service struct {
	store *store.Store
	opts  Options
	key   []byte

	mu      sync.Mutex
	clients map[string]*startgg.Client // per session hash
	dev     *startgg.Client
	poll    *startgg.Client
	refresh sync.Mutex // one token refresh at a time

	pending map[string]pendingLogin // logins finished in another browser, waiting for "yes, here"
}

// pendingLogin is a finished start.gg login that came back in a different
// browser than the one that started it (on phones the start.gg app often
// opens the return link in the default browser). It becomes a session only
// after the person confirms on that page, so nobody can be logged into
// someone else's account by a link alone.
type pendingLogin struct {
	session store.Session
	raw     string // session cookie value
	isTO    bool
	next    string
	expires time.Time
}

// loginTimeout is how long a started login stays valid.
const loginTimeout = 10 * time.Minute

// New creates the service. The HMAC key for OAuth state is created once and
// kept in the database, so logins survive a restart.
func New(ctx context.Context, st *store.Store, opts Options) (*Service, error) {
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: 20 * time.Second}
	}
	if opts.TokenURL == "" {
		opts.TokenURL = TokenURL
	}
	if opts.RefreshURL == "" {
		opts.RefreshURL = RefreshURL
	}
	if opts.TournamentSlug == nil {
		opts.TournamentSlug = func() string { return "" }
	}
	if opts.PublicURL == nil {
		opts.PublicURL = func() string { return "" }
	}
	s := &Service{store: st, opts: opts, clients: map[string]*startgg.Client{}, pending: map[string]pendingLogin{}}

	keyHex, err := st.Setting(ctx, settingKey)
	if errors.Is(err, store.ErrNotFound) {
		keyHex = hex.EncodeToString(randomBytes(32))
		err = st.SetSetting(ctx, settingKey, keyHex)
	}
	if err != nil {
		return nil, err
	}
	if s.key, err = hex.DecodeString(keyHex); err != nil {
		return nil, err
	}

	if opts.DevToken != "" {
		s.dev = s.newClient(startgg.StaticToken(opts.DevToken))
	}
	s.poll = s.newClient(tokenFunc(s.pollToken))
	return s, nil
}

func (s *Service) newClient(ts startgg.TokenSource) *startgg.Client {
	return startgg.New(ts, startgg.Options{Endpoint: s.opts.APIEndpoint})
}

// ---------------------------------------------------------------------------
// Credentials
// ---------------------------------------------------------------------------

// Credentials returns the OAuth app credentials (settings, else environment).
func (s *Service) Credentials(ctx context.Context) Credentials {
	var c Credentials
	if err := s.store.JSONSetting(ctx, settingCreds, &c); err == nil && c.ClientID != "" {
		return c
	}
	return s.opts.EnvCreds
}

// SetCredentials stores the OAuth app credentials (setup page).
func (s *Service) SetCredentials(ctx context.Context, c Credentials) error {
	c.ClientID = strings.TrimSpace(c.ClientID)
	c.ClientSecret = strings.TrimSpace(c.ClientSecret)
	if c.ClientID == "" || c.ClientSecret == "" {
		return errors.New("client ID and secret are required")
	}
	return s.store.SetJSONSetting(ctx, settingCreds, c)
}

// Configured reports whether logins are possible.
func (s *Service) Configured(ctx context.Context) bool {
	c := s.Credentials(ctx)
	return c.ClientID != "" && c.ClientSecret != ""
}

// ---------------------------------------------------------------------------
// Clients
// ---------------------------------------------------------------------------

// PollClient acts with the developer token, else the most recently active
// TO login. Use HasPollToken to know whether it currently has one.
func (s *Service) PollClient() *startgg.Client {
	if s.dev != nil {
		return s.dev
	}
	return s.poll
}

// HasPollToken reports whether the poll client has a token right now.
func (s *Service) HasPollToken() bool {
	if s.dev != nil {
		return true
	}
	_, err := s.store.LatestTOSession(context.Background())
	return err == nil
}

func (s *Service) pollToken(ctx context.Context) (string, error) {
	se, err := s.store.LatestTOSession(ctx)
	if err != nil {
		return "", &startgg.Error{Kind: startgg.KindAuth, Message: "no TO is logged in"}
	}
	return s.validToken(ctx, se)
}

// ClientFor returns a client that acts as the given session.
func (s *Service) ClientFor(ctx context.Context, session string) (*startgg.Client, error) {
	if session == DevSession {
		if s.dev == nil {
			return nil, errors.New("developer token no longer configured")
		}
		return s.dev, nil
	}
	if _, err := s.store.SessionByHash(ctx, session); err != nil {
		return nil, errors.New("the login that queued this action has ended; resolve it as TO")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.clients[session]
	if c == nil {
		c = s.newClient(tokenFunc(func(ctx context.Context) (string, error) {
			se, err := s.store.SessionByHash(ctx, session)
			if err != nil {
				return "", &startgg.Error{Kind: startgg.KindAuth, Message: "logged out"}
			}
			return s.validToken(ctx, se)
		}))
		s.clients[session] = c
	}
	return c, nil
}

// validToken returns the session's access token, refreshing it first when
// it expires within a day.
func (s *Service) validToken(ctx context.Context, se store.Session) (string, error) {
	if time.Until(time.Unix(se.ExpiresAt, 0)) > 24*time.Hour {
		return se.AccessToken, nil
	}
	s.refresh.Lock()
	defer s.refresh.Unlock()
	// Someone else may have refreshed it meanwhile.
	if cur, err := s.store.SessionByHash(ctx, se.IDHash); err == nil {
		se = cur
		if time.Until(time.Unix(se.ExpiresAt, 0)) > 24*time.Hour {
			return se.AccessToken, nil
		}
	}
	tok, err := s.exchange(ctx, s.opts.RefreshURL, map[string]string{
		"grant_type":    "refresh_token",
		"refresh_token": se.RefreshToken,
		"scope":         se.Scopes,
	})
	if err != nil {
		if time.Now().Unix() < se.ExpiresAt {
			log.Printf("auth: refresh for %s failed, using current token: %v", se.GamerTag, err)
			return se.AccessToken, nil
		}
		return "", err
	}
	if tok.RefreshToken == "" {
		tok.RefreshToken = se.RefreshToken
	}
	exp := time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second).Unix()
	if err := s.store.UpdateSessionTokens(ctx, se.IDHash, tok.AccessToken, tok.RefreshToken, exp); err != nil {
		return "", err
	}
	return tok.AccessToken, nil
}

type tokenFunc func(ctx context.Context) (string, error)

func (f tokenFunc) Token(ctx context.Context) (string, error) { return f(ctx) }

// ---------------------------------------------------------------------------
// Identity
// ---------------------------------------------------------------------------

// Identify returns who sent the request. On the laptop itself, the
// developer token (if configured) counts as TO without a login.
func (s *Service) Identify(r *http.Request) (Identity, bool) {
	if c, err := r.Cookie(SessionCookie); err == nil && c.Value != "" {
		hash := hashToken(c.Value)
		if se, err := s.store.SessionByHash(r.Context(), hash); err == nil {
			if time.Since(time.Unix(se.LastSeen, 0)) > time.Minute {
				_ = s.store.TouchSession(r.Context(), hash)
			}
			return Identity{Session: hash, UserID: se.UserID, Name: se.GamerTag, IsTO: se.IsTO}, true
		}
	}
	if s.dev != nil && isLoopback(r) {
		return Identity{Session: DevSession, Name: "TO (developer token)", IsTO: true, Dev: true}, true
	}
	return Identity{}, false
}

// RecheckTO re-evaluates every session's TO rights (after the tournament
// changed).
func (s *Service) RecheckTO(ctx context.Context) {
	sessions, err := s.store.AllSessions(ctx)
	if err != nil {
		return
	}
	slug := s.opts.TournamentSlug()
	if slug == "" {
		return
	}
	for _, se := range sessions {
		if !strings.Contains(se.Scopes, "tournament.manager") {
			continue
		}
		c, err := s.ClientFor(ctx, se.IDHash)
		if err != nil {
			continue
		}
		isTO, err := s.adminOf(ctx, c, se.UserID, slug)
		if err != nil {
			log.Printf("auth: TO check for %s: %v", se.GamerTag, err)
			continue
		}
		_ = s.store.SetSessionTO(ctx, se.IDHash, isTO)
	}
}

func (s *Service) adminOf(ctx context.Context, c *startgg.Client, userID, slug string) (bool, error) {
	resp, err := startgg.TournamentAdmins(startgg.WithPriority(ctx, startgg.PriorityInteractive), c, slug)
	if err != nil {
		return false, err
	}
	t := resp.Tournament
	if t == nil {
		return false, nil
	}
	if t.Owner != nil && t.Owner.Id != nil && string(*t.Owner.Id) == userID {
		return true, nil
	}
	for _, a := range t.Admins {
		if a != nil && a.Id != nil && string(*a.Id) == userID {
			return true, nil
		}
	}
	return false, nil
}

// ---------------------------------------------------------------------------
// HTTP: /auth/login, /auth/callback, /auth/logout
// ---------------------------------------------------------------------------

type statePayload struct {
	Origin string `json:"o"`
	Nonce  string `json:"n"`
	Role   string `json:"r"`
	Next   string `json:"x"`
	At     int64  `json:"t"` // Unix seconds when the login started
}

// Login starts the start.gg login: /auth/login?role=to|player&next=/path
func (s *Service) Login(w http.ResponseWriter, r *http.Request) {
	creds := s.Credentials(r.Context())
	if creds.ClientID == "" {
		page(w, http.StatusServiceUnavailable, "Login is not set up yet",
			"The TO has to enter the start.gg OAuth app on the setup page of the laptop running BetterStartGG first.")
		return
	}
	origin, ok := s.requestOrigin(r)
	if !ok {
		page(w, http.StatusBadRequest, "Cannot log in from this address",
			"Open BetterStartGG via its IP address (e.g. http://192.168.x.x:8420) or localhost, then try again.")
		return
	}
	role := r.URL.Query().Get("role")
	if role != "to" {
		role = "player"
	}
	if role == "to" && public.Is(r) {
		page(w, http.StatusForbidden, "TO login only at the venue",
			"Over the internet only players can log in. Log in as TO on the venue Wi-Fi or on the laptop.")
		return
	}
	nonce := base64.RawURLEncoding.EncodeToString(randomBytes(16))
	state := s.signState(statePayload{Origin: origin, Nonce: nonce, Role: role, Next: safeNext(r.URL.Query().Get("next")), At: time.Now().Unix()})
	http.SetCookie(w, &http.Cookie{
		Name: nonceCookie, Value: nonce, Path: "/auth", MaxAge: int(loginTimeout.Seconds()),
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: public.Is(r),
	})
	scopes := ScopesPlayer
	if role == "to" {
		scopes = ScopesTO
	}
	q := url.Values{
		"response_type": {"code"},
		"client_id":     {creds.ClientID},
		"scope":         {scopes},
		"redirect_uri":  {RedirectURI},
		"state":         {state},
	}
	http.Redirect(w, r, AuthorizeURL+"?"+q.Encode(), http.StatusFound)
}

// Callback finishes the login (the relay forwards here).
func (s *Service) Callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	st, err := s.verifyState(q.Get("state"))
	if err != nil {
		page(w, http.StatusBadRequest, "Login failed", "The login link is invalid or expired. Please start again.")
		return
	}
	if origin, _ := s.requestOrigin(r); origin != st.Origin {
		page(w, http.StatusBadRequest, "Login failed", "The login came back to a different address. Please start again.")
		return
	}
	c, err := r.Cookie(nonceCookie)
	sameBrowser := err == nil && hmac.Equal([]byte(c.Value), []byte(st.Nonce))
	if !sameBrowser && time.Since(time.Unix(st.At, 0)) > loginTimeout {
		page(w, http.StatusBadRequest, "Login failed", "This login took too long. Please start again.")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: nonceCookie, Path: "/auth", MaxAge: -1})
	if e := q.Get("error"); e != "" {
		page(w, http.StatusForbidden, "Login cancelled", "start.gg did not grant access ("+e+").")
		return
	}
	code := q.Get("code")
	if code == "" {
		page(w, http.StatusBadRequest, "Login failed", "start.gg returned no code.")
		return
	}

	ctx := r.Context()
	scopes := ScopesPlayer
	if st.Role == "to" {
		scopes = ScopesTO
	}
	tok, err := s.exchange(ctx, s.opts.TokenURL, map[string]string{
		"grant_type": "authorization_code",
		"code":       code,
		"scope":      scopes,
	})
	if err != nil {
		log.Printf("auth: code exchange: %v", err)
		page(w, http.StatusBadGateway, "Login failed", "start.gg did not accept the login: "+err.Error())
		return
	}

	client := s.newClient(startgg.StaticToken(tok.AccessToken))
	me, err := startgg.CurrentUser(startgg.WithPriority(ctx, startgg.PriorityInteractive), client)
	if err != nil || me.CurrentUser == nil || me.CurrentUser.Id == nil {
		page(w, http.StatusBadGateway, "Login failed", "Could not read your start.gg profile.")
		return
	}
	userID := string(*me.CurrentUser.Id)
	name := deref(me.CurrentUser.Slug)
	if p := me.CurrentUser.Player; p != nil && p.GamerTag != nil && *p.GamerTag != "" {
		name = *p.GamerTag
	}

	isTO := false
	if st.Role == "to" {
		if slug := s.opts.TournamentSlug(); slug != "" {
			isTO, err = s.adminOf(ctx, client, userID, slug)
			if err != nil {
				log.Printf("auth: TO check: %v", err)
			}
		} else {
			// First run, no tournament chosen yet: whoever sits at the
			// laptop sets it up. Rechecked once a tournament is chosen.
			isTO = isLoopback(r)
		}
	}

	raw := base64.RawURLEncoding.EncodeToString(randomBytes(32))
	se := store.Session{
		IDHash:       hashToken(raw),
		UserID:       userID,
		GamerTag:     name,
		Scopes:       scopes,
		AccessToken:  tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		ExpiresAt:    time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second).Unix(),
		IsTO:         isTO,
		Device:       r.UserAgent(),
	}
	if !sameBrowser {
		// Came back in another browser: ask before logging this one in.
		token := base64.RawURLEncoding.EncodeToString(randomBytes(24))
		s.mu.Lock()
		for k, p := range s.pending {
			if time.Now().After(p.expires) {
				delete(s.pending, k)
			}
		}
		s.pending[token] = pendingLogin{session: se, raw: raw, isTO: isTO, next: st.Next, expires: time.Now().Add(loginTimeout)}
		s.mu.Unlock()
		confirmPage(w, name, token)
		return
	}
	s.startSession(w, r, se, raw, isTO, st.Role, st.Next)
}

// Finish completes a login that came back in another browser, once the
// person confirmed "log me in here" (POST /auth/finish, form field t).
func (s *Service) Finish(w http.ResponseWriter, r *http.Request) {
	token := r.PostFormValue("t")
	s.mu.Lock()
	p, ok := s.pending[token]
	delete(s.pending, token)
	s.mu.Unlock()
	if !ok || time.Now().After(p.expires) {
		page(w, http.StatusBadRequest, "Login failed", "This login expired. Please start again.")
		return
	}
	role := "player"
	if strings.Contains(p.session.Scopes, "tournament.manager") {
		role = "to"
	}
	s.startSession(w, r, p.session, p.raw, p.isTO, role, p.next)
}

// startSession stores the session, sets its cookie and goes on to next.
func (s *Service) startSession(w http.ResponseWriter, r *http.Request, se store.Session, raw string, isTO bool, role, next string) {
	ctx := r.Context()
	name := se.GamerTag
	if err := s.store.CreateSession(ctx, se); err != nil {
		page(w, http.StatusInternalServerError, "Login failed", err.Error())
		return
	}
	// The session was created with is_to; make sure the flag is stored.
	_ = s.store.SetSessionTO(ctx, se.IDHash, isTO)
	_ = s.store.Audit(ctx, name, r.RemoteAddr, "login", map[string]any{"role": role, "isTO": isTO})
	http.SetCookie(w, &http.Cookie{
		Name: SessionCookie, Value: raw, Path: "/", MaxAge: int(sessionMaxAge.Seconds()),
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: public.Is(r),
	})
	if isTO && s.opts.OnTOLogin != nil {
		s.opts.OnTOLogin()
	}
	// A non-admin TO login lands on the TO page too, which explains it.
	http.Redirect(w, r, next, http.StatusFound)
}

// Logout ends this device's session.
func (s *Service) Logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(SessionCookie); err == nil {
		hash := hashToken(c.Value)
		if se, err := s.store.SessionByHash(r.Context(), hash); err == nil {
			_ = s.store.Audit(r.Context(), se.GamerTag, r.RemoteAddr, "logout", nil)
		}
		_ = s.store.DeleteSession(r.Context(), hash)
		s.mu.Lock()
		delete(s.clients, hash)
		s.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: SessionCookie, Path: "/", MaxAge: -1})
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	TokenType    string `json:"token_type"`
}

// exchange posts to start.gg's token or refresh endpoint.
func (s *Service) exchange(ctx context.Context, endpoint string, fields map[string]string) (tokenResponse, error) {
	creds := s.Credentials(ctx)
	body := map[string]string{
		"client_id":     creds.ClientID,
		"client_secret": creds.ClientSecret,
		"redirect_uri":  RedirectURI,
	}
	for k, v := range fields {
		body[k] = v
	}
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return tokenResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := s.opts.HTTPClient.Do(req)
	if err != nil {
		return tokenResponse{}, &startgg.Error{Kind: startgg.KindNetwork, Message: err.Error()}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var tok tokenResponse
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &tok) != nil || tok.AccessToken == "" {
		msg := strings.TrimSpace(string(raw))
		var e struct {
			Message string `json:"message"`
			Error   string `json:"error"`
			Desc    string `json:"error_description"`
		}
		if json.Unmarshal(raw, &e) == nil {
			msg = strings.TrimSpace(e.Message + " " + e.Error + " " + e.Desc)
		}
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return tokenResponse{}, &startgg.Error{Kind: startgg.KindAuth, Status: resp.StatusCode,
			Message: fmt.Sprintf("HTTP %d: %s", resp.StatusCode, msg)}
	}
	if tok.ExpiresIn <= 0 {
		tok.ExpiresIn = 7 * 24 * 3600
	}
	return tok, nil
}

func (s *Service) signState(p statePayload) string {
	b, _ := json.Marshal(p)
	payload := base64.RawURLEncoding.EncodeToString(b)
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (s *Service) verifyState(state string) (statePayload, error) {
	var p statePayload
	payload, sig, ok := strings.Cut(state, ".")
	if !ok {
		return p, errors.New("malformed state")
	}
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(payload))
	want := base64.RawURLEncoding.EncodeToString(m.Sum(nil))
	if !hmac.Equal([]byte(sig), []byte(want)) {
		return p, errors.New("bad state signature")
	}
	b, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return p, err
	}
	return p, json.Unmarshal(b, &p)
}

// requestOrigin returns http://host:port as the browser used it, if the
// relay page will accept it (private IPv4 or localhost). Through the
// internet tunnel it is the tunnel URL BetterStartGG started itself.
func (s *Service) requestOrigin(r *http.Request) (string, bool) {
	if public.Is(r) {
		u := s.opts.PublicURL()
		return u, u != ""
	}
	host := r.Host
	h := host
	if hh, _, err := net.SplitHostPort(host); err == nil {
		h = hh
	}
	if h == "localhost" {
		return "http://" + host, true
	}
	ip := net.ParseIP(h).To4()
	if ip == nil || !(ip.IsPrivate() || ip.IsLoopback()) {
		return "", false
	}
	return "http://" + host, true
}

// safeNext only allows same-site paths.
func safeNext(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.HasPrefix(next, "/\\") {
		return "/"
	}
	return next
}

func isLoopback(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// page renders a small standalone HTML message (login errors happen before
// the app is loaded).
// confirmPage asks whether to log in as name in this browser.
func confirmPage(w http.ResponseWriter, name, token string) {
	esc := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	// Lets the browser send this page's Origin with the form post (no-referrer would make it "null").
	w.Header().Set("Referrer-Policy", "same-origin")
	fmt.Fprintf(w, `<!DOCTYPE html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Finish login</title></head><body style="font:16px/1.5 system-ui;background:#111;color:#eee;display:grid;place-items:center;min-height:100vh;margin:0">
<main style="max-width:32rem;padding:1.5rem"><h1 style="font-size:1.3rem">Log in as %s?</h1>
<p>The login came back in a different browser than the one it started in (the start.gg app often does that). Continue here?</p>
<form method="post" action="/auth/finish"><input type="hidden" name="t" value="%s">
<button style="font:inherit;padding:.7rem 1.2rem;background:#4f8cff;color:#fff;border:0;border-radius:8px;width:100%%">Yes, log me in as %s</button></form>
<p style="color:#9aa0a6;font-size:.9rem">Not you, or you didn't just log in? <a style="color:#8ab4ff" href="/">Cancel</a>.</p></main></body></html>`,
		esc(name), esc(token), esc(name))
}

func page(w http.ResponseWriter, status int, title, text string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	esc := func(s string) string {
		r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
		return r.Replace(s)
	}
	fmt.Fprintf(w, `<!DOCTYPE html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>%s</title></head><body style="font:16px/1.5 system-ui;background:#111;color:#eee;display:grid;place-items:center;min-height:100vh;margin:0">
<main style="max-width:32rem;padding:1.5rem"><h1 style="font-size:1.3rem">%s</h1><p>%s</p><p><a style="color:#8ab4ff" href="/">Back to BetterStartGG</a></p></main></body></html>`,
		esc(title), esc(title), esc(text))
}
