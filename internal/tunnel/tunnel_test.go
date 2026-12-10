package tunnel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestParseURL(t *testing.T) {
	cases := map[string]string{
		"2026-12-07T10:00:00Z INF |  https://brave-lion-x1.trycloudflare.com                       |": "https://brave-lion-x1.trycloudflare.com",
		"INF Requesting new quick Tunnel on trycloudflare.com...":                                     "",
		"ERR failed to request https://api.trycloudflare.com/tunnel":                                  "",
		"https://evil.trycloudflare.com.attacker.example":                                             "https://evil.trycloudflare.com",
	}
	for in, want := range cases {
		if got := ParseURL(in); got != want {
			t.Errorf("ParseURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAssetName(t *testing.T) {
	for _, c := range []struct{ os, arch, want string }{
		{"windows", "amd64", "cloudflared-windows-amd64.exe"},
		{"linux", "amd64", "cloudflared-linux-amd64"},
		{"darwin", "arm64", "cloudflared-darwin-arm64.tgz"},
	} {
		got, _, err := AssetName(c.os, c.arch)
		if err != nil || got != c.want {
			t.Errorf("%s/%s: %q %v", c.os, c.arch, got, err)
		}
	}
	if _, _, err := AssetName("plan9", "amd64"); err == nil {
		t.Error("plan9 should have no asset")
	}
}

// fakeRelease serves a release whose asset for this platform has body and
// the given digest.
func fakeRelease(t *testing.T, body []byte, digest string) *httptest.Server {
	asset, _, err := AssetName(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Skip(err)
	}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/release":
			fmt.Fprintf(w, `{"tag_name":"2026.1.0","assets":[{"name":%q,"browser_download_url":%q,"digest":%q}]}`,
				asset, "https://github.com/cloudflare/cloudflared/releases/download/2026.1.0/"+asset, digest)
		default:
			w.Write(body)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// rewrite sends every request to srv (the download URL is github.com).
type rewrite struct{ srv *httptest.Server }

func (rw rewrite) RoundTrip(r *http.Request) (*http.Response, error) {
	r2 := r.Clone(r.Context())
	r2.URL.Scheme = "http"
	r2.URL.Host = rw.srv.Listener.Addr().String()
	return http.DefaultTransport.RoundTrip(r2)
}

func TestDownloadChecksDigest(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("darwin asset is a tgz")
	}
	body := []byte("fake cloudflared")
	sum := sha256.Sum256(body)

	good := fakeRelease(t, body, "sha256:"+hex.EncodeToString(sum[:]))
	dir := t.TempDir()
	m := New(Options{ToolsDir: dir, ReleaseAPI: good.URL + "/release", HTTPClient: &http.Client{Transport: rewrite{good}}})
	p, err := m.download(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != string(body) {
		t.Fatalf("saved %q", b)
	}
	// Found next time without downloading.
	if p2, err := m.binary(context.Background()); err != nil || p2 != p {
		t.Fatalf("binary: %q %v", p2, err)
	}

	bad := fakeRelease(t, body, "sha256:"+hex.EncodeToString(make([]byte, 32)))
	m = New(Options{ToolsDir: t.TempDir(), ReleaseAPI: bad.URL + "/release", HTTPClient: &http.Client{Transport: rewrite{bad}}})
	if _, err := m.download(context.Background()); err == nil {
		t.Fatal("corrupt download accepted")
	}
	none := fakeRelease(t, body, "")
	m = New(Options{ToolsDir: t.TempDir(), ReleaseAPI: none.URL + "/release", HTTPClient: &http.Client{Transport: rewrite{none}}})
	if _, err := m.download(context.Background()); err == nil {
		t.Fatal("download without digest accepted")
	}
}

// TestHelperProcess plays cloudflared in TestRunReportsURL.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("BSG_FAKE_CLOUDFLARED") != "1" {
		return
	}
	fmt.Fprintln(os.Stderr, "INF Requesting new quick Tunnel on trycloudflare.com...")
	fmt.Fprintln(os.Stderr, "INF |  https://calm-otter-42.trycloudflare.com  |")
	time.Sleep(time.Minute)
	os.Exit(0)
}

func TestRunReportsURL(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, exeName())
	if err := os.WriteFile(bin, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	changes := make(chan Status, 10)
	m := New(Options{
		Target:   "http://127.0.0.1:1",
		ToolsDir: dir,
		OnChange: func(s Status) { changes <- s },
		Command: func(ctx context.Context, _ string, args ...string) *exec.Cmd {
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=TestHelperProcess")
			cmd.Env = append(os.Environ(), "BSG_FAKE_CLOUDFLARED=1")
			return cmd
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.SetEnabled(ctx, true)
	deadline := time.After(10 * time.Second)
	for {
		select {
		case s := <-changes:
			if s.State == StateRunning {
				if s.URL != "https://calm-otter-42.trycloudflare.com" || m.URL() != s.URL {
					t.Fatalf("status %+v", s)
				}
				m.SetEnabled(ctx, false)
				if st := m.Status(); st.State != StateOff || m.URL() != "" {
					t.Fatalf("after stop: %+v", st)
				}
				return
			}
		case <-deadline:
			t.Fatalf("no URL; status %+v", m.Status())
		}
	}
}

// A download that stops sending is given up after stallTimeout; a slow one
// that keeps sending is not cut off.
func TestDownloadStall(t *testing.T) {
	old := stallTimeout
	stallTimeout = 300 * time.Millisecond
	defer func() { stallTimeout = old }()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		for i := 0; i < 5; i++ { // slow but steady: 5 × 200 ms, longer than stallTimeout in total
			_, _ = w.Write(make([]byte, 10))
			w.(http.Flusher).Flush()
			time.Sleep(200 * time.Millisecond)
		}
		if r.URL.Path == "/slow" {
			_, _ = w.Write(make([]byte, 50))
			return
		}
		<-r.Context().Done() // then nothing more
	}))
	defer srv.Close()
	m := New(Options{ToolsDir: t.TempDir()})

	if b, err := m.get(context.Background(), srv.URL+"/slow"); err != nil || len(b) != 100 {
		t.Fatalf("slow download: %d bytes, %v", len(b), err)
	}
	start := time.Now()
	_, err := m.get(context.Background(), srv.URL+"/stall")
	if err == nil || !strings.Contains(err.Error(), "no data") {
		t.Fatalf("stalled download: %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("gave up only after %s", time.Since(start))
	}
}
