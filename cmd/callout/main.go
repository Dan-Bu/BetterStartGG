// Command callout is the portable Callout server: copy the binary
// to a USB stick, double-click it at the venue. It keeps its data in a
// "data" folder next to the binary, serves the UI to the venue network and
// opens the TO's browser.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Dan-Bu/BetterStartGG/internal/actions"
	"github.com/Dan-Bu/BetterStartGG/internal/api"
	"github.com/Dan-Bu/BetterStartGG/internal/auth"
	"github.com/Dan-Bu/BetterStartGG/internal/ladder"
	"github.com/Dan-Bu/BetterStartGG/internal/live"
	"github.com/Dan-Bu/BetterStartGG/internal/schedule"
	"github.com/Dan-Bu/BetterStartGG/internal/seeding"
	"github.com/Dan-Bu/BetterStartGG/internal/store"
	"github.com/Dan-Bu/BetterStartGG/internal/syncer"
	"github.com/Dan-Bu/BetterStartGG/internal/tunnel"
	"github.com/Dan-Bu/BetterStartGG/internal/webdist"
)

// version is set at build time: -ldflags "-X main.version=..."
var version = "dev"

func main() {
	port := flag.Int("port", 8420, "port to listen on (next free port is used if taken)")
	dataDir := flag.String("data", "", "data folder (default: 'data' next to the binary)")
	noBrowser := flag.Bool("no-browser", false, "do not open a browser on start")
	flag.Parse()

	dir, err := resolveDataDir(*dataDir)
	if err != nil {
		fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		fatal(fmt.Errorf("create data folder: %w", err))
	}

	portExplicit := false
	flag.Visit(func(f *flag.Flag) { portExplicit = portExplicit || f.Name == "port" })

	// Started twice (e.g. double-clicked again)? Use the running instance.
	if url, ok := runningInstance(*port); ok {
		if portExplicit {
			fatal(fmt.Errorf("port %d is used by another Callout (%s); close it first", *port, url))
		}
		fmt.Println("Callout is already running:", url)
		if !*noBrowser {
			openBrowser(url)
		}
		return
	}

	ln, actualPort, err := listen(*port, portExplicit)
	if err != nil {
		fatal(err)
	}

	st, err := store.Open(databasePath(dir))
	if err != nil {
		fatal(fmt.Errorf("open database: %w", err))
	}
	defer st.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	// start.gg access: the TO logs in with start.gg (OAuth). For development
	// a personal token in STARTGG_TOKEN (env or ./.env) works without login.
	loadDotEnv(".env")
	hub := live.NewHub()
	var poller *syncer.Poller

	// Internet access for players: a Cloudflare quick tunnel to a second,
	// loopback-only port whose requests are restricted (see api.PublicHandler).
	publicLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fatal(fmt.Errorf("listen for the tunnel: %w", err))
	}
	exeDir := ""
	if exe, err := os.Executable(); err == nil {
		exeDir = filepath.Dir(exe)
	}
	tun := tunnel.New(tunnel.Options{
		Target:   "http://" + publicLn.Addr().String(),
		ToolsDir: filepath.Join(dir, "tools"),
		ExeDirs:  []string{exeDir},
		OnChange: func(st tunnel.Status) {
			hub.Publish("tunnel", st)
			if st.State == tunnel.StateRunning {
				fmt.Println("From anywhere:  ", st.URL)
			}
		},
	})
	authSvc, err := auth.New(ctx, st, auth.Options{
		DevToken: os.Getenv("STARTGG_TOKEN"),
		EnvCreds: auth.Credentials{
			ClientID:     os.Getenv("STARTGG_CLIENT_ID"),
			ClientSecret: os.Getenv("STARTGG_CLIENT_SECRET"),
		},
		TournamentSlug: func() string { return poller.Snapshot().Config.TournamentSlug },
		OnTOLogin:      func() { poller.Wake() },
		PublicURL:      tun.URL,
	})
	if err != nil {
		fatal(fmt.Errorf("auth: %w", err))
	}
	poller = syncer.New(ctx, authSvc.PollClient(), st, hub)
	poller.SetTokenCheck(authSvc.HasPollToken)
	actionSvc := actions.New(st, poller, hub, authSvc.ClientFor)
	go poller.Run(ctx)
	go actionSvc.Run(ctx)
	// Order of ready sets; automatic mode calls them to free stations.
	scheduleSvc := schedule.New(ctx, st, poller, actionSvc, hub)
	go scheduleSvc.Run(ctx)

	ladderSvc, err := ladder.New(ctx, st, hub, ladder.Options{
		Event: func() (string, string) {
			snap := poller.Snapshot()
			name := snap.Config.TournamentSlug
			if snap.Overview != nil && snap.Overview.Name != nil {
				name = *snap.Overview.Name
			}
			return snap.Config.TournamentSlug, name
		},
	})
	if err != nil {
		fatal(fmt.Errorf("ladder: %w", err))
	}
	go ladderSvc.Run(ctx)

	lanURLs := lanURLs(actualPort)
	apiSrv := api.New(api.Deps{
		Info:     api.Info{Version: version, LANURLs: lanURLs},
		UI:       webdist.FS(),
		UIBuilt:  webdist.Built(),
		Store:    st,
		Hub:      hub,
		Poller:   poller,
		Auth:     authSvc,
		Actions:  actionSvc,
		Schedule: scheduleSvc,
		Seeding:  seeding.New(st, poller),
		Ladder:   ladderSvc,
		Tunnel:   tun,
		BaseCtx:  ctx,
	})
	srv := &http.Server{
		Handler: apiSrv,
		// Long-lived SSE streams: no write timeout; guard slow headers only.
		ReadHeaderTimeout: 10 * time.Second,
	}
	publicSrv := &http.Server{
		Handler:           apiSrv.PublicHandler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second, // long-polls answer within 25 s
	}

	local := fmt.Sprintf("http://localhost:%d", actualPort)
	fmt.Println("Callout", version)
	fmt.Println("Data folder:  ", dir)
	fmt.Println("On this laptop:", local)
	for _, u := range lanURLs {
		fmt.Println("On venue Wi-Fi:", u)
	}
	if !authSvc.HasPollToken() {
		fmt.Println("Not logged in to start.gg yet: open the page above and log in as TO.")
	}
	fmt.Println("Close this window or press Ctrl+C to stop.")

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			fatal(err)
		}
	}()
	go func() {
		if err := publicSrv.Serve(publicLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("tunnel port: %v", err)
		}
	}()
	tun.CleanupStale() // a cloudflared from a run that was killed
	var tunnelOn bool
	if err := st.JSONSetting(ctx, api.SettingTunnel, &tunnelOn); err == nil && tunnelOn {
		fmt.Println("Starting internet access for players (Cloudflare tunnel)…")
		tun.SetEnabled(ctx, true)
	}
	if !*noBrowser {
		openBrowser(local)
	}

	<-ctx.Done()
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tun.SetEnabled(context.Background(), false)
	_ = publicSrv.Shutdown(shutdown)
	_ = srv.Shutdown(shutdown)
}

// resolveDataDir returns the data folder: explicit flag, else "data" next
// to the executable. Under `go run` the executable lives in a temp build
// folder, so fall back to ./data there.
func resolveDataDir(flagVal string) (string, error) {
	if flagVal != "" {
		return filepath.Abs(flagVal)
	}
	exe, err := os.Executable()
	if err != nil {
		return filepath.Abs("data")
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	exeDir := filepath.Dir(exe)
	if strings.HasPrefix(exeDir, os.TempDir()) || strings.Contains(exeDir, "go-build") {
		return filepath.Abs("data")
	}
	return filepath.Join(exeDir, "data"), nil
}

// listen binds all interfaces so phones on the venue network can connect,
// trying the next ports if the preferred one is taken.
// With an explicit -port only that port is tried, so tools pointing at it
// (the Angular dev proxy) never silently talk to a different instance.
func listen(preferred int, exact bool) (net.Listener, int, error) {
	if exact {
		ln, err := net.Listen("tcp", fmt.Sprintf(":%d", preferred))
		if err != nil {
			return nil, 0, fmt.Errorf("port %d is in use: %w", preferred, err)
		}
		return ln, preferred, nil
	}
	var lastErr error
	for p := preferred; p < preferred+20; p++ {
		ln, err := net.Listen("tcp", fmt.Sprintf(":%d", p))
		if err == nil {
			return ln, p, nil
		}
		lastErr = err
	}
	return nil, 0, fmt.Errorf("no free port from %d: %w", preferred, lastErr)
}

// lanURLs lists http://<ip>:port for each private IPv4 address of this machine.
func lanURLs(port int) []string {
	var urls []string
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipn.IP.To4()
			if ip == nil || !ip.IsPrivate() {
				continue
			}
			urls = append(urls, fmt.Sprintf("http://%s:%d", ip, port))
		}
	}
	return urls
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		log.Printf("could not open browser (%v); open %s manually", err, url)
	}
}

// fatal prints the error and, when started by double-click, keeps the
// window open long enough to read it.
func fatal(err error) {
	fmt.Fprintln(os.Stderr, "Error:", err)
	// Keep a double-clicked console window open; under the debugger
	// (BSG_NO_PAUSE, set in .vscode/launch.json) exit right away instead.
	if os.Getenv("BSG_NO_PAUSE") == "" {
		fmt.Fprintln(os.Stderr, "Press Enter to exit.")
		_, _ = fmt.Scanln()
	}
	os.Exit(1)
}

// loadDotEnv sets variables from a KEY=VALUE file (development convenience)
// without overriding the real environment.
func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			if _, exists := os.LookupEnv(k); !exists {
				os.Setenv(k, strings.Trim(v, `"'`))
			}
		}
	}
}

// databasePath is data/callout.db. A database from before the app was renamed
// (betterstartgg.db) is moved there first, so nothing is lost; if it can't be
// moved, it is used where it is.
func databasePath(dir string) string {
	path := filepath.Join(dir, "callout.db")
	old := filepath.Join(dir, "betterstartgg.db")
	if _, err := os.Stat(path); err == nil {
		return path
	}
	if _, err := os.Stat(old); err != nil {
		return path
	}
	if err := os.Rename(old, path); err != nil {
		log.Printf("database: keeping %s (%v)", old, err)
		return old
	}
	// SQLite's side files belong to the database: move them along.
	for _, ext := range []string{"-wal", "-shm"} {
		if err := os.Rename(old+ext, path+ext); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("database: moving %s: %v", old+ext, err)
		}
	}
	log.Printf("database: renamed %s to %s", filepath.Base(old), filepath.Base(path))
	return path
}

// runningInstance reports whether a Callout server already answers on
// port, returning its local URL.
func runningInstance(port int) (string, bool) {
	url := fmt.Sprintf("http://localhost:%d", port)
	c := http.Client{Timeout: 700 * time.Millisecond}
	resp, err := c.Get(url + "/api/health")
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	var h struct {
		Status string `json:"status"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&h) != nil || h.Status != "ok" {
		return "", false
	}
	return url, true
}
