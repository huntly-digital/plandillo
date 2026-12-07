//go:build desktop

// Plandillo as a desktop application: the server from internal/server runs in-process on 127.0.0.1 and a Wails
// window shows its pages, or those of a remote installation. Build with `make desktop`. The parts that need no
// Wails (settings, port choice, address checks, the /api/desktop routes) are in internal/desktop and tested there.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/services/dock"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"

	"plandillo/internal/config"
	"plandillo/internal/desktop"
	"plandillo/internal/server"
	"plandillo/internal/service"
	"plandillo/internal/store"
)

//go:embed assets/icon.png
var iconPNG []byte

//go:embed assets/tray@2x.png
var trayPNG []byte

//go:embed assets/error.html
var errorHTML string

const defaultPort = 7777

func main() {
	dataDir := flag.String("data", "", "data directory (default: the user's application data folder)")
	flag.Parse()
	dir := *dataDir
	if dir == "" {
		var err error
		if dir, err = desktop.DataDir(); err != nil {
			fatal(err)
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		fatal(err)
	}
	logFile, err := desktop.OpenLog(dir)
	if err != nil {
		fatal(err)
	}
	defer func() { _ = logFile.Close() }()
	slog.SetDefault(server.NewLogger(io.MultiWriter(os.Stderr, logFile), slog.LevelInfo, false))
	lang = desktop.SystemLang()
	settings, err := desktop.LoadSettings(dir)
	if err != nil {
		slog.Warn("settings ignored", "err", err)
	}
	d := &desktopApp{dir: dir, settings: settings, started: make(chan struct{}), morningReset: make(chan struct{}, 1)}
	if err := d.run(); err != nil {
		slog.Error("desktop", "err", err)
		os.Exit(1)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}

type desktopApp struct {
	dir string

	mu        sync.Mutex // settings and saveTimer
	settings  desktop.Settings
	saveTimer *time.Timer

	app      *application.App
	win      application.Window
	notifier *notifications.NotificationService // nil where the platform cannot show notifications
	dock     *dock.DockService

	base         string        // http://127.0.0.1:<port>, the embedded server
	started      chan struct{} // closed once the Wails application runs, so dialogs can be shown
	cancel       context.CancelFunc
	done         chan error // server.Run's result
	morningReset chan struct{}
	updating     atomic.Bool // an update is downloading or installed, until the relaunch
}

func (d *desktopApp) run() error {
	hooks := &desktop.App{
		Version: service.Version,
		OpenURL: func(u string) error { return d.app.Browser.OpenURL(u) },
		Autostart: func() bool {
			on, err := d.app.Autostart.IsEnabled()
			if err != nil {
				slog.Warn("autostart state", "err", err)
			}
			return on
		},
		SetAutostart: func(on bool) error {
			if on {
				return d.app.Autostart.Enable()
			}
			return d.app.Autostart.Disable()
		},
		AgentDone:        func(slug string, t store.Task) { go d.agentDone(slug, t) },
		Connect:          d.connect,
		Notifications:    func() (bool, string) { s := d.current(); return s.Notifications, s.Morning },
		SetNotifications: d.setNotifications,
	}
	exe, _ := os.Executable()
	if bundle := desktop.BundlePath(exe); bundle != "" { // a terminal build has no bundle to replace
		hooks.Update = func(version string) error { return d.installUpdate(version, bundle) }
	}

	d.dock = dock.New()
	services := []application.Service{application.NewService(d.dock)}
	if runtime.GOOS != "darwin" || strings.Contains(exe, ".app/Contents/MacOS/") { // macOS needs a bundle identifier
		d.notifier = notifications.New()
		services = append(services, application.NewService(d.notifier))
	}
	d.app = application.New(application.Options{
		Name:        "Plandillo",
		Description: "Plandillo " + service.Version,
		Icon:        iconPNG,
		Services:    services,
		Logger:      slog.Default(),
		Mac:         application.MacOptions{ActivationPolicy: application.ActivationPolicyRegular},
		SingleInstance: &application.SingleInstanceOptions{UniqueID: "dev.plandillo.desktop",
			OnSecondInstanceLaunch: func(application.SecondInstanceData) { d.show() }},
		KeyBindings:       map[string]func(application.Window){"cmd+w": func(application.Window) { d.win.Hide() }},
		RawMessageHandler: d.message,
		OnShutdown:        d.stopServer,
	})
	// From here on this is the only instance: application.New ends a second launch (SingleInstance) before it
	// touches the port, the settings or the database. Another Plandillo (the Docker image, a native server) may own
	// the default port: then the app offers to show that board instead of a second one, and its server takes
	// another port.
	local := fmt.Sprintf("http://127.0.0.1:%d", defaultPort)
	existing := d.settings.Mode == "local" && desktop.IsPlandillo(context.Background(), local)
	ports := []int{defaultPort, d.settings.Port}
	if existing || (d.settings.Mode == "remote" && d.settings.RemoteURL == local) { // that port stays the other board's, even while it is down
		ports = ports[1:]
	}
	ln, err := desktop.Listen(ports...)
	if err != nil {
		return err
	}
	d.base = "http://" + ln.Addr().String()
	d.update(func(s *desktop.Settings) { s.Port = desktop.Port(ln) })
	d.startServer(ln, hooks)
	d.win = d.app.Window.NewWithOptions(d.windowOptions())
	// A hook, not a listener: listeners run concurrently with Wails' own closing listener, which destroys the window.
	d.win.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) { e.Cancel(); d.win.Hide() })
	d.win.OnWindowEvent(events.Common.WindowDidMove, d.frameChanged)
	d.win.OnWindowEvent(events.Common.WindowDidResize, d.frameChanged)
	d.app.Event.OnApplicationEvent(events.Common.ThemeChanged, func(*application.ApplicationEvent) { d.win.SetBackgroundColour(d.background()) })
	d.app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) { d.show() })
	d.app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		close(d.started)
		go d.afterStart(existing)
	})
	d.menus()
	if d.notifier != nil {
		d.notifier.OnNotificationResponse(func(r notifications.NotificationResult) {
			if p, ok := r.Response.UserInfo["path"].(string); ok && strings.HasPrefix(p, "/") {
				d.navigate(d.base + p)
				return
			}
			d.show()
		})
	}
	return d.app.Run()
}

// afterStart finishes what needs the running application: the dialog about an existing board, notification
// permission, the remote page or the badge, and the background loops.
func (d *desktopApp) afterStart(existing bool) {
	if r := d.current().Window; r != nil {
		// Wails 3.1 creates the window a pixel smaller than asked (windowNew), so a frame saved from Bounds would
		// shrink by a pixel per launch; setting the exact frame once the window exists keeps it stable.
		d.win.SetBounds(application.Rect{X: r.X, Y: r.Y, Width: r.W, Height: r.H})
	}
	if existing {
		origin := fmt.Sprintf("http://127.0.0.1:%d", defaultPort)
		if d.ask(fmt.Sprintf(T("Plandillo is already running at %s"), origin), T("Open that board in this window, or keep a separate board in the app?"), T("Open existing"), T("Separate board")) {
			d.setRemote(origin)
		}
	}
	if s := d.current(); s.Notifications && d.notifier != nil {
		if ok, err := d.notifier.RequestNotificationAuthorization(); err != nil || !ok {
			slog.Warn("notifications not allowed", "ok", ok, "err", err)
		}
	}
	if d.current().Mode == "remote" {
		d.showRemote(false)
	}
	go d.morningLoop()
	for {
		d.refreshBadge()
		time.Sleep(15 * time.Minute)
	}
}

// ask shows a question with two buttons and reports whether the first was chosen.
func (d *desktopApp) ask(title, message, yes, no string) bool {
	answer := make(chan bool, 1)
	q := d.app.Dialog.Question().SetTitle(title).SetMessage(message)
	q.AddButton(yes).SetAsDefault().OnClick(func() { answer <- true })
	q.AddButton(no).SetAsCancel().OnClick(func() { answer <- false })
	q.Show()
	return <-answer
}

// startServer runs the embedded server on ln. A failure after the application started is shown and ends the app.
func (d *desktopApp) startServer(ln net.Listener, hooks *desktop.App) {
	cfg, err := config.Validate(config.Config{Addr: ln.Addr().String(), DB: filepath.Join(d.dir, "plandillo.db"),
		BackupDir: filepath.Join(d.dir, "backups"), AllowedHosts: []string{"localhost", "127.0.0.1"},
		LogLevel: slog.LevelInfo, Loc: time.Local, UpdateCheck: true})
	if err != nil {
		fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.cancel = cancel
	d.done = make(chan error, 1)
	go func() {
		err := server.Run(ctx, cfg, ln, server.Options{Desktop: hooks})
		d.done <- err
		if err != nil && ctx.Err() == nil {
			slog.Error("embedded server", "err", err)
			<-d.started
			d.app.Dialog.Error().SetTitle(T("The local board could not start")).SetMessage(err.Error()).Show()
			d.app.Quit()
		}
	}()
}

func (d *desktopApp) stopServer() {
	d.cancel()
	select {
	case <-d.done:
	case <-time.After(10 * time.Second):
		slog.Error("embedded server did not stop in 10 s")
	}
}

// installUpdate replaces the bundle with the release and relaunches the app once the page has its 204. One at a
// time: a second click while the first downloads (the page remounts the row with its button) must not start a
// second swap.
func (d *desktopApp) installUpdate(version, bundle string) error {
	if !d.updating.CompareAndSwap(false, true) {
		return desktop.Refused("an update is already installing")
	}
	if err := desktop.InstallUpdate(context.Background(), version, bundle); err != nil {
		d.updating.Store(false)
		return err
	}
	slog.Info("updated, relaunching", "version", version, "app", bundle)
	go func() {
		time.Sleep(time.Second)
		d.relaunch(bundle)
	}()
	return nil
}

// relaunch starts the bundle once this process is gone: a second instance started while this one still runs would
// only hand over to it (SingleInstance) and exit. The helper outlives this process in its own session.
// shortcut: macOS only (open, Setsid); Windows and Linux need their own relaunch.
func (d *desktopApp) relaunch(bundle string) {
	cmd := exec.Command("/bin/sh", "-c", `while kill -0 "$1" 2>/dev/null; do sleep 0.2; done; exec open "$2"`, "relaunch", strconv.Itoa(os.Getpid()), bundle)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		slog.Error("relaunch", "err", err)
	}
	d.app.Quit()
}

func (d *desktopApp) windowOptions() application.WebviewWindowOptions {
	o := application.WebviewWindowOptions{
		Name: "main", Title: "Plandillo", URL: d.startURL(),
		Width: 1200, Height: 800, MinWidth: 360, MinHeight: 400, InitialPosition: application.WindowCentered,
		BackgroundColour: d.background(),
		Mac: application.MacWindow{
			// The page draws the top 36 px itself (html[data-desktop]); the traffic lights sit on them.
			TitleBar: application.MacTitleBarHiddenInset, InvisibleTitleBarHeight: 36,
			WebviewPreferences: application.MacWebviewPreferences{
				AllowsBackForwardNavigationGestures: application.Disabled, AllowsMagnification: application.Disabled,
				ApplicationNameForUserAgent: "Plandillo/" + service.Version, // the page detects the app by it
			},
		},
	}
	if r := d.current().Window; r != nil && r.W >= o.MinWidth && r.H >= o.MinHeight {
		o.InitialPosition, o.X, o.Y, o.Width, o.Height = application.WindowXY, r.X, r.Y, r.W, r.H
	}
	return o
}

func (d *desktopApp) startURL() string {
	if s := d.current(); s.Mode == "remote" {
		return s.RemoteURL + "/"
	}
	return d.base + "/"
}

func (d *desktopApp) background() application.RGBA {
	if d.app.Env.IsDarkMode() {
		return application.NewRGB(10, 10, 10) // --bg of the dark theme
	}
	return application.NewRGB(255, 255, 255)
}

// frameChanged remembers the window frame half a second after the last move or resize.
func (d *desktopApp) frameChanged(*application.WindowEvent) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.saveTimer != nil {
		d.saveTimer.Stop()
	}
	d.saveTimer = time.AfterFunc(500*time.Millisecond, func() {
		b := d.win.Bounds()
		d.update(func(s *desktop.Settings) { s.Window = &desktop.Rect{X: b.X, Y: b.Y, W: b.Width, H: b.Height} })
	})
}

func (d *desktopApp) current() desktop.Settings {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.settings
}

// update changes the settings and writes them.
func (d *desktopApp) update(fn func(*desktop.Settings)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	fn(&d.settings)
	if err := d.settings.Save(d.dir); err != nil {
		slog.Error("save settings", "err", err)
	}
}

func (d *desktopApp) menus() {
	m := d.app.Menu.New()
	if runtime.GOOS == "darwin" {
		m.AddRole(application.AppMenu)
	}
	board := m.AddSubmenu(T("Board"))
	board.Add(T("Today")).SetAccelerator("cmd+1").OnClick(func(*application.Context) { d.navigate(d.origin() + "/") })
	board.Add(T("New task")).SetAccelerator("cmd+n").OnClick(func(*application.Context) { d.navigate(d.origin() + "/?open=new-task") })
	board.Add(T("Open in browser")).OnClick(func(*application.Context) { d.openExternal(d.origin() + "/") })
	board.Add(T("Copy MCP address")).OnClick(func(*application.Context) { d.copyMCP() })
	board.AddSeparator()
	board.Add(T("App settings…")).SetAccelerator("cmd+,").OnClick(func(*application.Context) { d.navigate(d.base + "/settings/app") })
	board.Add(T("Local board")).OnClick(func(*application.Context) { d.setLocal() })
	m.AddRole(application.EditMenu)
	m.AddRole(application.WindowMenu)
	d.app.Menu.SetApplicationMenu(m)

	tray := d.app.Menu.New()
	tray.Add(T("Open Plandillo")).OnClick(func(*application.Context) { d.show() })
	tray.Add(T("Today")).OnClick(func(*application.Context) { d.navigate(d.origin() + "/") })
	tray.Add(T("New task")).OnClick(func(*application.Context) { d.navigate(d.origin() + "/?open=new-task") })
	tray.Add(T("Copy MCP address")).OnClick(func(*application.Context) { d.copyMCP() })
	tray.AddSeparator()
	tray.Add(T("Local board")).OnClick(func(*application.Context) { d.setLocal() })
	tray.AddSeparator()
	tray.Add(T("Quit Plandillo")).OnClick(func(*application.Context) { d.app.Quit() })
	d.app.SystemTray.New().SetTemplateIcon(trayPNG).SetMenu(tray)
}

// origin is the installation the window shows.
func (d *desktopApp) origin() string {
	if s := d.current(); s.Mode == "remote" {
		return s.RemoteURL
	}
	return d.base
}

// mcpURL is the embedded server's MCP endpoint as the setup guides spell it on the default port.
func (d *desktopApp) mcpURL() string {
	port := d.current().Port
	if port == defaultPort {
		return fmt.Sprintf("http://localhost:%d/mcp", port)
	}
	return fmt.Sprintf("http://127.0.0.1:%d/mcp", port)
}

func (d *desktopApp) show() {
	d.win.Show()
	d.win.Focus()
}

func (d *desktopApp) navigate(u string) {
	d.win.SetURL(u)
	d.show()
}

// copyMCP copies the local board's MCP address. A remote board's address is on its own Integrations page: copying
// the hidden local board's would point an agent at tasks the user never sees.
func (d *desktopApp) copyMCP() {
	if d.current().Mode != "local" {
		slog.Info("copy MCP address skipped: a remote board is shown")
		return
	}
	d.app.Clipboard.SetText(d.mcpURL())
}

func (d *desktopApp) openExternal(u string) {
	if err := d.app.Browser.OpenURL(u); err != nil {
		slog.Warn("open in browser", "url", u, "err", err)
	}
}

// message handles what a page posts through the WebView's message handler: the error page's buttons, and
// {"open": url} from a page that cannot reach /api/desktop/open (a remote installation).
func (d *desktopApp) message(_ application.Window, msg string, origin *application.OriginInfo) {
	// Only the window's own page may drive the app: the sandboxed HTML previews (agent documents) see the same bridge.
	// shortcut: Wails fills IsMainFrame on macOS only, add the frame check of Windows and Linux with PLD-200.
	if origin == nil || !origin.IsMainFrame {
		return
	}
	switch msg {
	case "retry":
		go d.showRemote(true)
	case "local":
		go d.setLocal()
	default:
		var m struct {
			Open string `json:"open"`
		}
		if json.Unmarshal([]byte(msg), &m) != nil || m.Open == "" {
			return
		}
		if u, err := url.Parse(m.Open); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.User == nil {
			go d.openExternal(u.String())
		}
	}
}

// connect is the /api/desktop/connect route: show the installation at raw instead of the local board.
func (d *desktopApp) connect(raw string) error {
	origin, err := desktop.CheckRemote(context.Background(), raw)
	if err != nil {
		return err
	}
	d.setRemote(origin)
	return nil
}

// setRemote shows origin; the embedded server keeps running for MCP clients and the way back.
func (d *desktopApp) setRemote(origin string) {
	d.update(func(s *desktop.Settings) { s.Mode, s.RemoteURL = "remote", origin })
	d.win.SetURL(origin + "/")
	d.refreshBadge()
}

func (d *desktopApp) setLocal() {
	d.update(func(s *desktop.Settings) { s.Mode = "local" })
	d.navigate(d.base + "/")
	d.refreshBadge()
}

// showRemote checks the remote installation and shows the error page when it does not answer; with load it also
// loads the installation (at start the window already loads it on its own).
func (d *desktopApp) showRemote(load bool) {
	origin := d.current().RemoteURL
	if _, err := desktop.CheckRemote(context.Background(), origin); err != nil {
		slog.Warn("remote installation", "origin", origin, "err", err)
		d.win.SetHTML(strings.ReplaceAll(errorHTML, "{{origin}}", html.EscapeString(origin)))
		return
	}
	if load {
		d.win.SetURL(origin + "/")
	}
}

func (d *desktopApp) setNotifications(enabled bool, morning string) error {
	if enabled && d.notifier != nil {
		ok, err := d.notifier.RequestNotificationAuthorization()
		if err != nil {
			return err
		}
		if !ok {
			return desktop.Refused("notifications are turned off for Plandillo in the system settings")
		}
	}
	d.update(func(s *desktop.Settings) { s.Notifications, s.Morning = enabled, morning })
	select {
	case d.morningReset <- struct{}{}:
	default:
	}
	go d.refreshBadge()
	return nil
}

// agentDone is the AgentDone hook, off the request goroutine: badge, then a notification that opens the task.
func (d *desktopApp) agentDone(slug string, t store.Task) {
	d.refreshBadge()
	if d.notifier == nil || !d.current().Notifications {
		return
	}
	err := d.notifier.SendNotification(notifications.NotificationOptions{ID: "task-" + t.Code, Title: T("An agent finished a task"),
		Body: t.Code + " · " + t.Title, Data: map[string]any{"path": "/" + slug + "/t/" + t.Code}})
	if err != nil {
		slog.Warn("notification", "err", err)
	}
}

// refreshBadge shows the number of open tasks planned for today on the dock icon; the local board only, because
// the app has no session with a remote installation.
func (d *desktopApp) refreshBadge() {
	n := 0
	if s := d.current(); s.Mode == "local" && s.Notifications {
		n = d.todayOpen()
	}
	var err error
	if n == 0 {
		err = d.dock.RemoveBadge()
	} else {
		err = d.dock.SetBadge(strconv.Itoa(n))
	}
	if err != nil {
		slog.Warn("dock badge", "err", err)
	}
}

func (d *desktopApp) todayOpen() int {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", d.base+"/api/today?date="+time.Now().Format("2006-01-02"), nil)
	if err != nil {
		return 0
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		slog.Warn("today", "err", err)
		return 0
	}
	defer func() { _ = res.Body.Close() }()
	var out struct {
		Tasks []struct {
			StatusCategory string `json:"status_category"`
		} `json:"tasks"`
	}
	if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&out) != nil {
		slog.Warn("today", "status", res.StatusCode)
		return 0
	}
	n := 0
	for _, t := range out.Tasks {
		if t.StatusCategory != "done" {
			n++
		}
	}
	return n
}

// morningLoop sends the morning summary at the chosen local time. It checks once a minute rather than sleeping
// until then, so a laptop that was asleep at that time gets the summary within a minute of waking.
func (d *desktopApp) morningLoop() {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	next, ok := desktop.NextMorning(time.Now(), d.current().Morning)
	for {
		select {
		case <-tick.C:
			if ok && !time.Now().Before(next) {
				d.morningSummary()
				next, ok = desktop.NextMorning(time.Now(), d.current().Morning)
			}
		case <-d.morningReset:
			next, ok = desktop.NextMorning(time.Now(), d.current().Morning)
		}
	}
}

func (d *desktopApp) morningSummary() {
	if s := d.current(); d.notifier == nil || !s.Notifications || s.Mode != "local" {
		return
	}
	n := d.todayOpen()
	body := fmt.Sprintf(T("Tasks for today: %d"), n)
	if n == 0 {
		body = T("Nothing planned for today. Plan your day")
	}
	err := d.notifier.SendNotification(notifications.NotificationOptions{ID: "morning", Title: T("Today's plan"), Body: body, Data: map[string]any{"path": "/"}})
	if err != nil {
		slog.Warn("notification", "err", err)
	}
	d.refreshBadge()
}
