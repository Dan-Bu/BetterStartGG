// Package tunnel runs a Cloudflare quick tunnel (cloudflared, no account) so
// players can reach Callout from outside the venue network.
//
// cloudflared is looked up next to the Callout binary, then in
// data/tools; if missing it is downloaded from Cloudflare's GitHub release
// and its sha256 checked against the digest GitHub publishes for the asset.
package tunnel

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

// State of the tunnel.
const (
	StateOff         = "off"
	StateDownloading = "downloading"
	StateStarting    = "starting"
	StateRunning     = "running"
	StateError       = "error"
)

// Status is shown on the setup page and used for QR codes.
type Status struct {
	Enabled bool   `json:"enabled"`
	State   string `json:"state"`
	URL     string `json:"url,omitempty"` // https://<random>.trycloudflare.com
	Error   string `json:"error,omitempty"`
	// Progress of the cloudflared download, e.g. "23 of 55 MB".
	Progress string `json:"progress,omitempty"`
}

// stallTimeout: a download giving no data this long is given up (and
// retried). Slow connections are fine as long as data keeps coming.
var stallTimeout = 60 * time.Second

// Options configures the manager.
type Options struct {
	Target   string   // local URL cloudflared forwards to, e.g. http://127.0.0.1:51234
	ToolsDir string   // data/tools: downloaded cloudflared lives here
	ExeDirs  []string // other folders to look for cloudflared (next to the binary)
	OnChange func(Status)

	// For tests.
	HTTPClient *http.Client
	ReleaseAPI string
	Command    func(ctx context.Context, bin string, args ...string) *exec.Cmd
}

// Manager starts and supervises cloudflared.
type Manager struct {
	opts Options

	mu     sync.Mutex
	status Status
	cancel context.CancelFunc
	done   chan struct{}
}

const releaseAPI = "https://api.github.com/repos/cloudflare/cloudflared/releases/latest"

// New returns a stopped manager.
func New(opts Options) *Manager {
	if opts.HTTPClient == nil {
		// No total time limit: the download is ~60 MB and venue internet can
		// be slow. Stalls are caught by stallTimeout instead.
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.ResponseHeaderTimeout = 30 * time.Second
		opts.HTTPClient = &http.Client{Transport: t}
	}
	if opts.ReleaseAPI == "" {
		opts.ReleaseAPI = releaseAPI
	}
	if opts.Command == nil {
		opts.Command = exec.CommandContext
	}
	return &Manager{opts: opts, status: Status{State: StateOff}}
}

// Status returns the current status.
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status
}

// URL returns the public URL while the tunnel runs, else "".
func (m *Manager) URL() string {
	st := m.Status()
	if st.State != StateRunning {
		return ""
	}
	return st.URL
}

// SetEnabled starts or stops the tunnel. ctx bounds the tunnel's lifetime
// (the app's lifetime).
func (m *Manager) SetEnabled(ctx context.Context, on bool) {
	m.mu.Lock()
	running := m.cancel != nil
	m.mu.Unlock()
	if on == running {
		return
	}
	if !on {
		m.stop()
		m.set(Status{State: StateOff})
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	m.mu.Lock()
	m.cancel, m.done = cancel, done
	m.mu.Unlock()
	m.set(Status{Enabled: true, State: StateStarting})
	go func() {
		defer close(done)
		m.supervise(runCtx)
	}()
}

func (m *Manager) stop() {
	m.mu.Lock()
	cancel, done := m.cancel, m.done
	m.cancel, m.done = nil, nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

func (m *Manager) set(st Status) {
	m.mu.Lock()
	changed := m.status != st
	m.status = st
	m.mu.Unlock()
	if changed && m.opts.OnChange != nil {
		m.opts.OnChange(st)
	}
}

// supervise keeps cloudflared running, restarting it with backoff.
func (m *Manager) supervise(ctx context.Context) {
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		bin, err := m.binary(ctx)
		if err == nil {
			started := time.Now()
			err = m.run(ctx, bin)
			if time.Since(started) > time.Minute {
				backoff = 2 * time.Second // it ran fine for a while
			}
		}
		if ctx.Err() != nil {
			return
		}
		msg := "the tunnel stopped"
		if err != nil {
			msg = err.Error()
		}
		log.Printf("tunnel: %s; retrying in %s", msg, backoff)
		m.set(Status{Enabled: true, State: StateError, Error: msg})
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, time.Minute)
	}
}

var urlRe = regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com`)

// ParseURL finds the quick tunnel URL in a line of cloudflared's output.
func ParseURL(line string) string {
	u := urlRe.FindString(line)
	if u == "https://api.trycloudflare.com" {
		return "" // the API cloudflared talks to, not the tunnel
	}
	return u
}

// run starts cloudflared and blocks until it exits.
func (m *Manager) run(ctx context.Context, bin string) error {
	m.set(Status{Enabled: true, State: StateStarting})
	// cloudflared shares Callout's console and dies with it.
	cmd := m.opts.Command(ctx, bin, "tunnel", "--no-autoupdate", "--url", m.opts.Target)
	out, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	cmd.Stdout = cmd.Stderr // cloudflared logs to stderr; keep both in one stream
	setParentDeath(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start cloudflared: %w", err)
	}
	if err := afterStart(cmd); err != nil {
		log.Printf("tunnel: %v (a leftover cloudflared is ended on the next start)", err)
	}
	m.writePID(cmd.Process.Pid, bin)
	defer m.removePID()
	sc := bufio.NewScanner(out)
	var last string
	for sc.Scan() {
		line := sc.Text()
		if u := ParseURL(line); u != "" {
			m.set(Status{Enabled: true, State: StateRunning, URL: u})
			log.Printf("tunnel: players can use %s", u)
		}
		if strings.Contains(line, " ERR ") {
			last = line
		}
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return nil
	}
	if last != "" {
		return fmt.Errorf("cloudflared: %s", trimLog(last))
	}
	if err != nil {
		return fmt.Errorf("cloudflared exited: %w", err)
	}
	return errors.New("cloudflared exited")
}

// trimLog drops cloudflared's timestamp and level prefix.
func trimLog(line string) string {
	if _, rest, ok := strings.Cut(line, " ERR "); ok {
		line = rest
	}
	if len(line) > 200 {
		line = line[:200]
	}
	return strings.TrimSpace(line)
}

// ---------------------------------------------------------------- binary

// AssetName is the release asset for this platform, and whether it is a .tgz.
func AssetName(goos, goarch string) (string, bool, error) {
	switch goos {
	case "windows":
		if goarch == "amd64" || goarch == "386" {
			return "cloudflared-windows-" + goarch + ".exe", false, nil
		}
	case "linux":
		switch goarch {
		case "amd64", "386", "arm64", "arm":
			return "cloudflared-linux-" + goarch, false, nil
		}
	case "darwin":
		if goarch == "amd64" || goarch == "arm64" {
			return "cloudflared-darwin-" + goarch + ".tgz", true, nil
		}
	}
	return "", false, fmt.Errorf("no cloudflared download for %s/%s", goos, goarch)
}

func exeName() string {
	if runtime.GOOS == "windows" {
		return "cloudflared.exe"
	}
	return "cloudflared"
}

// binary returns a usable cloudflared, downloading it once if needed.
func (m *Manager) binary(ctx context.Context) (string, error) {
	asset, _, assetErr := AssetName(runtime.GOOS, runtime.GOARCH)
	var names []string
	names = append(names, exeName())
	if assetErr == nil {
		names = append(names, strings.TrimSuffix(asset, ".tgz"))
	}
	dirs := append([]string{}, m.opts.ExeDirs...)
	dirs = append(dirs, m.opts.ToolsDir)
	for _, d := range dirs {
		for _, n := range names {
			p := filepath.Join(d, n)
			if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Size() > 0 {
				return p, nil
			}
		}
	}
	if assetErr != nil {
		return "", assetErr
	}
	m.set(Status{Enabled: true, State: StateDownloading})
	return m.download(ctx)
}

type release struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name   string `json:"name"`
		URL    string `json:"browser_download_url"`
		Digest string `json:"digest"` // "sha256:<hex>"
	} `json:"assets"`
}

// download fetches cloudflared for this platform into ToolsDir.
func (m *Manager) download(ctx context.Context) (string, error) {
	asset, tgz, err := AssetName(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return "", err
	}
	var rel release
	if err := m.getJSON(ctx, m.opts.ReleaseAPI, &rel); err != nil {
		return "", fmt.Errorf("find cloudflared download: %w", err)
	}
	var url, digest string
	for _, a := range rel.Assets {
		if a.Name == asset {
			url, digest = a.URL, a.Digest
		}
	}
	want, ok := strings.CutPrefix(digest, "sha256:")
	if url == "" || !ok || len(want) != 64 {
		return "", fmt.Errorf("cloudflared %s has no checked download for this computer; put %s next to Callout", rel.TagName, exeName())
	}
	if !strings.HasPrefix(url, "https://github.com/cloudflare/cloudflared/releases/download/") {
		return "", fmt.Errorf("unexpected cloudflared download address %q", url)
	}
	body, err := m.get(ctx, url)
	if err != nil {
		return "", fmt.Errorf("download cloudflared: %w", err)
	}
	sum := sha256.Sum256(body)
	if got := hex.EncodeToString(sum[:]); !strings.EqualFold(got, want) {
		return "", fmt.Errorf("cloudflared download is corrupt (sha256 %s, expected %s)", got, want)
	}
	if tgz {
		if body, err = untarFile(body, "cloudflared"); err != nil {
			return "", fmt.Errorf("unpack cloudflared: %w", err)
		}
	}
	if err := os.MkdirAll(m.opts.ToolsDir, 0o700); err != nil {
		return "", err
	}
	dst := filepath.Join(m.opts.ToolsDir, exeName())
	tmp := dst + ".part"
	if err := os.WriteFile(tmp, body, 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return "", err
	}
	log.Printf("tunnel: downloaded cloudflared %s to %s", rel.TagName, dst)
	return dst, nil
}

func (m *Manager) get(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Callout")
	// Cancelled when no data arrives for stallTimeout.
	parent := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	req = req.WithContext(ctx)
	stall := time.AfterFunc(stallTimeout, cancel)
	defer stall.Stop()
	stalled := func(err error) error {
		if parent.Err() == nil && ctx.Err() != nil {
			return fmt.Errorf("no data from %s for %s; check the internet connection", req.URL.Host, stallTimeout)
		}
		return err
	}

	resp, err := m.opts.HTTPClient.Do(req)
	if err != nil {
		return nil, stalled(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, req.URL.Host)
	}
	var buf bytes.Buffer
	chunk := make([]byte, 64<<10)
	var shown time.Time
	for {
		n, err := resp.Body.Read(chunk)
		if n > 0 {
			buf.Write(chunk[:n])
			stall.Reset(stallTimeout)
			if buf.Len() > 200<<20 {
				return nil, fmt.Errorf("download from %s is too large", req.URL.Host)
			}
			if big := resp.ContentLength > 1<<20; big && time.Since(shown) > 500*time.Millisecond {
				shown = time.Now()
				m.progress(buf.Len(), resp.ContentLength)
			}
		}
		if errors.Is(err, io.EOF) {
			return buf.Bytes(), nil
		}
		if err != nil {
			return nil, stalled(err)
		}
	}
}

// progress shows how far the cloudflared download is.
func (m *Manager) progress(done int, total int64) {
	m.mu.Lock()
	st := m.status
	m.mu.Unlock()
	if st.State != StateDownloading {
		return
	}
	st.Progress = fmt.Sprintf("%d of %d MB", done>>20, total>>20)
	m.set(st)
}

func (m *Manager) getJSON(ctx context.Context, url string, v any) error {
	b, err := m.get(ctx, url)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// untarFile returns the file named name from a .tgz.
func untarFile(tgz []byte, name string) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(tgz))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil, fmt.Errorf("%s not in archive", name)
		}
		if err != nil {
			return nil, err
		}
		if filepath.Base(h.Name) == name && h.Typeflag == tar.TypeReg {
			return io.ReadAll(io.LimitReader(tr, 200<<20))
		}
	}
}
