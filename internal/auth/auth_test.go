package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Dan-Bu/BetterStartGG/internal/store"
)

func newTest(t *testing.T, slug string, admins string) (*Service, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	// Fake start.gg: token endpoint + GraphQL.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/token":
			var req map[string]string
			_ = json.Unmarshal(body, &req)
			if req["code"] != "good" || req["client_secret"] != "sec" {
				w.WriteHeader(http.StatusBadRequest)
				io.WriteString(w, `{"message":"bad code"}`)
				return
			}
			io.WriteString(w, `{"access_token":"AT","refresh_token":"RT","expires_in":604800}`)
		case "/gql":
			if r.Header.Get("Authorization") != "Bearer AT" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if strings.Contains(string(body), "TournamentAdmins") {
				io.WriteString(w, `{"data":{"tournament":{"id":1,"owner":{"id":999},"admins":`+admins+`}}}`)
				return
			}
			io.WriteString(w, `{"data":{"currentUser":{"id":42,"slug":"user/abc","player":{"id":7,"gamerTag":"Daigo"}}}}`)
		}
	}))
	t.Cleanup(srv.Close)

	s, err := New(context.Background(), st, Options{
		EnvCreds:       Credentials{ClientID: "cid", ClientSecret: "sec"},
		TournamentSlug: func() string { return slug },
		TokenURL:       srv.URL + "/token",
		APIEndpoint:    srv.URL + "/gql",
	})
	if err != nil {
		t.Fatal(err)
	}
	return s, st
}

// login runs /auth/login then /auth/callback like a browser on host.
func login(t *testing.T, s *Service, host, remote, role, code string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("GET", "http://"+host+"/auth/login?role="+role+"&next=/to", nil)
	req.RemoteAddr = remote
	rec := httptest.NewRecorder()
	s.Login(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("login: %d %s", rec.Code, rec.Body)
	}
	loc, _ := url.Parse(rec.Header().Get("Location"))
	if loc.Query().Get("redirect_uri") != RedirectURI {
		t.Fatalf("redirect_uri %q", loc.Query().Get("redirect_uri"))
	}
	state := loc.Query().Get("state")
	// The relay reads the origin from the state's first part.
	payload, _, _ := strings.Cut(state, ".")
	raw, _ := base64Decode(payload)
	if !strings.Contains(string(raw), `"o":"http://`+host+`"`) {
		t.Fatalf("state payload %s", raw)
	}

	cb := httptest.NewRequest("GET", "http://"+host+"/auth/callback?code="+code+"&state="+url.QueryEscape(state), nil)
	cb.RemoteAddr = remote
	for _, c := range rec.Result().Cookies() {
		cb.AddCookie(c)
	}
	out := httptest.NewRecorder()
	s.Callback(out, cb)
	return out
}

func TestLoginAsTOOfConfiguredTournament(t *testing.T) {
	s, _ := newTest(t, "tournament/x", `[{"id":42}]`)
	rec := login(t, s, "192.168.1.20:8420", "192.168.1.55:5000", "to", "good")
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/to" {
		t.Fatalf("callback: %d %s %s", rec.Code, rec.Header().Get("Location"), rec.Body)
	}
	var session *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == SessionCookie && c.Value != "" {
			session = c
		}
	}
	if session == nil || !session.HttpOnly {
		t.Fatal("no HttpOnly session cookie")
	}
	r := httptest.NewRequest("GET", "/api/me", nil)
	r.AddCookie(session)
	id, ok := s.Identify(r)
	if !ok || !id.IsTO || id.Name != "Daigo" || id.UserID != "42" {
		t.Fatalf("identity %+v %v", id, ok)
	}
	if !s.HasPollToken() {
		t.Fatal("TO login should give the poller a token")
	}
	if tok, err := s.pollToken(context.Background()); err != nil || tok != "AT" {
		t.Fatalf("poll token %q %v", tok, err)
	}
}

func TestPlayerIsNotTO(t *testing.T) {
	s, _ := newTest(t, "tournament/x", `null`)
	identify := func(rec *httptest.ResponseRecorder) Identity { return identifyWith(s, rec) }
	rec := login(t, s, "10.0.0.2:8420", "10.0.0.9:5000", "to", "good")
	if id := identify(rec); id.IsTO || id.Name != "Daigo" {
		t.Fatalf("non-admin got %+v", id)
	}
	if s.HasPollToken() {
		t.Fatal("a non-TO must not become the polling token")
	}
}

func TestFirstRunLaptopIsTO(t *testing.T) {
	s, _ := newTest(t, "", `null`)
	rec := login(t, s, "localhost:8420", "127.0.0.1:5000", "to", "good")
	if !identifyWith(s, rec).IsTO {
		t.Fatal("laptop should be TO on first run")
	}
	// …but not from a phone.
	s2, _ := newTest(t, "", `null`)
	rec = login(t, s2, "192.168.0.10:8420", "192.168.0.77:5000", "to", "good")
	if identifyWith(s2, rec).IsTO {
		t.Fatal("phone got TO on first run")
	}
}

func TestCallbackRejectsTampering(t *testing.T) {
	s, _ := newTest(t, "tournament/x", `[{"id":42}]`)
	if rec := login(t, s, "192.168.1.20:8420", "192.168.1.55:5000", "to", "bad"); rec.Code == http.StatusFound {
		t.Fatal("bad code accepted")
	}
	// Forged state.
	forged := s.signState(statePayload{Origin: "http://192.168.1.20:8420", Nonce: "n"})
	forged = forged[:len(forged)-2] + "xx"
	r := httptest.NewRequest("GET", "http://192.168.1.20:8420/auth/callback?code=good&state="+url.QueryEscape(forged), nil)
	r.AddCookie(&http.Cookie{Name: nonceCookie, Value: "n"})
	rec := httptest.NewRecorder()
	s.Callback(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("forged state: %d", rec.Code)
	}
	// Valid state but no nonce cookie (login started elsewhere).
	good := s.signState(statePayload{Origin: "http://192.168.1.20:8420", Nonce: "n"})
	r = httptest.NewRequest("GET", "http://192.168.1.20:8420/auth/callback?code=good&state="+url.QueryEscape(good), nil)
	rec = httptest.NewRecorder()
	s.Callback(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing nonce: %d", rec.Code)
	}
}

func TestRequestOriginAndNext(t *testing.T) {
	for host, ok := range map[string]bool{
		"localhost:8420": true, "127.0.0.1:8420": true, "192.168.0.5:8420": true, "10.1.2.3": true,
		"172.20.0.1:80": true, "8.8.8.8:8420": false, "evil.com": false, "[::1]:8420": false,
	} {
		r := httptest.NewRequest("GET", "http://x/", nil)
		r.Host = host
		if _, got := requestOrigin(r); got != ok {
			t.Errorf("%s: got %v", host, got)
		}
	}
	for in, want := range map[string]string{"/to": "/to", "//evil.com": "/", "https://evil.com": "/", "": "/", "/\\evil": "/"} {
		if got := safeNext(in); got != want {
			t.Errorf("safeNext(%q) = %q", in, got)
		}
	}
}

func base64Decode(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(s)
}

// identifyWith resolves the session cookie a callback response set.
func identifyWith(s *Service, rec *httptest.ResponseRecorder) Identity {
	r := httptest.NewRequest("GET", "/api/me", nil)
	for _, c := range rec.Result().Cookies() {
		if c.Name == SessionCookie && c.Value != "" {
			r.AddCookie(c)
		}
	}
	id, _ := s.Identify(r)
	return id
}
