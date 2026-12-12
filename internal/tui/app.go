package tui

import (
	"context"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"dodo/internal/clipboard"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/terminal"
	"github.com/gdamore/tcell/v3"
)

const (
	sidebarDefaultWidth  = 24
	sidebarMinWidth      = 14
	sidebarMaxWidth      = 44
	sidebarHideThreshold = 4
)

func sidebarMaxForScreen(screenW int) int {
	byCanvas := screenW - 25 // 1 col divider + at least 24 cols for canvas
	byRatio := (screenW * 2) / 5
	lim := min(sidebarMaxWidth, byCanvas, byRatio)
	if lim < sidebarMinWidth {
		return max(8, min(sidebarMinWidth, screenW/3))
	}
	return lim
}

// FocusTarget is a strongly-typed focus enum replacing the old 20+ string focus model.
type FocusTarget uint8

const (
	FocusAgentInput FocusTarget = iota
	FocusAgentLog
	FocusTerminal
	FocusDiff
	FocusFiles
	FocusConfig
	FocusSidebar
)

func (f FocusTarget) Label() string {
	switch f {
	case FocusAgentInput:
		return "Agent"
	case FocusAgentLog:
		return "Agent (Scroll)"
	case FocusTerminal:
		return "Terminal"
	case FocusDiff:
		return "Diff Review"
	case FocusFiles:
		return "Files (RO)"
	case FocusConfig:
		return "Config"
	case FocusSidebar:
		return "Workspaces"
	default:
		return "Agent"
	}
}

type clickTarget struct {
	rect core.Rect
	fn   func()
}

// AppOptions configures a new TUI workbench instance.
type AppOptions struct {
	Manager  *core.WorkspaceManager
	Config   config.Config
	Screen   tcell.Screen
	Daemon   *daemon.Server
	Headless bool
	Version  string
	OnQuit   func()
}

// App is the clean presentation & input-routing shell for dodo.
type App struct {
	mgr      *core.WorkspaceManager
	cfg      config.Config
	screen   tcell.Screen
	daemon   *daemon.Server
	headless bool
	version  string

	palette Palette
	styles  Styles
	ascii   bool
	clip    clipboard.Clipboard

	// Layout & focus state
	focus         FocusTarget
	sidebarOpen   bool
	sidebarManual bool
	sidebarWidth  int // 0 = auto default; >0 = user-resized width within [min, max]
	sidebarIdx    int
	prefix        string // "ctrl+space" when tmux-style fallback prefix is armed

	// Per-pane / per-workspace lightweight view state
	agentViews      map[int]*agentPaneView
	diffViews       map[int]*diffPaneView
	filesViews      map[int]*filesPaneView
	configViews     map[int]*configPaneView
	prStates        map[string]*prState // gh pull request cache keyed by workspace root
	prSeq           uint64              // monotonic gh request id; rejects stale results
	harnessDetectFn func(config.HarnessDetectOptions) []config.ExternalHarnessStatus

	// Modal overlay (Tier 1 input) with hierarchical back stack
	modal         *Modal
	modalStack    []*Modal
	inModalAction bool

	// Per-frame geometry & mouse hitboxes
	topBarRect     core.Rect
	sidebarRect    core.Rect
	sidebarDivider core.Rect
	canvasRect     core.Rect
	bottomBarRect  core.Rect
	dividers       []core.Divider
	dragSidebar    bool
	dragDivider    *core.LayoutNode
	dragAxis       core.SplitAxis
	dragBounds     core.Rect
	lastMouseBtns  tcell.ButtonMask
	clicks         []clickTarget

	// Transient toast notification & animation
	toast             string
	toastUntil        time.Time
	animFrame         int
	lastInboxNoticeID uint64

	// Event loop channels
	notifyCh  chan struct{}
	postCh    chan func()
	quitCh    chan struct{}
	quitOnce  sync.Once
	quitFlag  bool
	detachReq bool

	// Active daemon attachment state
	remoteTTY *daemon.RemoteTty
	screenMu  sync.Mutex
}

// New creates a TUI App bound to opts.Manager.
func New(opts AppOptions) *App {
	cfg := opts.Config
	if cfg.Shell == "" {
		cfg = config.Default()
	}
	pal, st := buildTheme(cfg.Theme)
	caps := terminal.DetectCurrentIconCapabilities()
	ascii := config.ResolveActivityIcons(cfg.ActivityIcons, caps) == "ascii"

	a := &App{
		mgr:         opts.Manager,
		cfg:         cfg,
		screen:      opts.Screen,
		daemon:      opts.Daemon,
		headless:    opts.Headless,
		version:     opts.Version,
		palette:     pal,
		styles:      st,
		ascii:       ascii,
		clip:        clipboard.Clipboard{},
		focus:       FocusAgentInput,
		sidebarOpen: true,
		agentViews:  map[int]*agentPaneView{},
		diffViews:   map[int]*diffPaneView{},
		filesViews:  map[int]*filesPaneView{},
		configViews: map[int]*configPaneView{},
		notifyCh:    make(chan struct{}, 1),
		postCh:      make(chan func(), 64),
		quitCh:      make(chan struct{}),
	}
	if len(cfg.LoadWarnings) > 0 {
		a.toast = "Config warning: " + cfg.LoadWarnings[0]
		a.toastUntil = time.Now().Add(6 * time.Second)
	}
	if opts.Manager != nil {
		if latestID, _ := opts.Manager.LatestInboxNotice(); latestID > 0 {
			a.lastInboxNoticeID = latestID
		}
	}
	return a
}

// Notify signals the event loop to repaint on the next tick/iteration.
func (a *App) Notify() {
	select {
	case a.notifyCh <- struct{}{}:
	default:
	}
}

// Post schedules fn to run safely on the single UI event loop.
func (a *App) Post(fn func()) {
	if fn == nil {
		return
	}
	select {
	case a.postCh <- fn:
	case <-a.quitCh:
	}
}

// Toast displays a brief transient message in the bottom bar.
func (a *App) Toast(msg string) {
	a.toast = msg
	a.toastUntil = time.Now().Add(3 * time.Second)
}

// RequestQuit stops the main event loop.
func (a *App) RequestQuit() {
	a.quitFlag = true
	a.quitOnce.Do(func() { close(a.quitCh) })
}

func (a *App) notifyConfigChanged(path string) {
	if path == "" {
		return
	}
	go func(p string) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		daemon.NotifyConfigChanged(ctx, p, "")
	}(path)
}

// SetTheme applies a theme preset live and optionally persists it to config.json.
func (a *App) SetTheme(name string, persist bool) {
	preset, ok := config.FindTheme(name)
	if !ok {
		return
	}
	a.cfg.Theme = preset.Theme
	a.palette, a.styles = buildTheme(a.cfg.Theme)
	a.mgr.UpdateConfig(a.cfg)
	if persist && a.cfg.FilePath != "" {
		if err := config.SaveTheme(a.cfg.FilePath, name); err != nil {
			a.Toast("Theme save failed: " + err.Error())
			return
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.Toast("Theme: " + preset.Label)
}

// reloadConfig reloads config.json + secrets sidecar from disk and applies them live.
func (a *App) reloadConfig(announce bool) {
	if a.cfg.FilePath == "" {
		if announce {
			a.Toast("No config file path configured")
		}
		return
	}
	fresh, err := config.Load(a.cfg.FilePath)
	if err != nil {
		a.Toast("Reload config failed: " + err.Error())
		return
	}
	a.cfg = fresh
	a.palette, a.styles = buildTheme(fresh.Theme)
	caps := terminal.DetectCurrentIconCapabilities()
	a.ascii = config.ResolveActivityIcons(fresh.ActivityIcons, caps) == "ascii"
	a.screenMu.Lock()
	scr := a.screen
	a.screenMu.Unlock()
	if scr != nil {
		if fresh.MouseCapture {
			scr.EnableMouse()
		} else {
			scr.DisableMouse()
		}
	}
	a.mgr.UpdateConfig(fresh)
	if len(fresh.LoadWarnings) > 0 {
		a.Toast("Config reloaded (warning: " + fresh.LoadWarnings[0] + ")")
	} else if announce {
		a.Toast("Config reloaded")
	}
}

// persistNativeConfig validates a mutated NativeAgentConfig copy, saves it
// atomically to config.json, and only publishes to memory / workspaces / daemons
// if both validation and disk persistence succeed.
func (a *App) persistNativeConfig(mutate func(na *config.NativeAgentConfig) error) error {
	candidate := config.CloneNativeAgentConfig(a.cfg.NativeAgent)
	if candidate.Providers == nil {
		candidate.Providers = config.DefaultNativeAgentProviders()
	}
	if err := mutate(&candidate); err != nil {
		return err
	}
	if err := config.ValidateNativeAgent(candidate); err != nil {
		return err
	}
	if a.cfg.FilePath != "" {
		if err := config.UpdateNativeAgentConfig(a.cfg.FilePath, mutate); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	a.cfg.NativeAgent = candidate
	a.mgr.UpdateConfig(a.cfg)
	return nil
}

// SyncFocusWithActivePane aligns a.focus with the active pane's kind whenever
// navigation/switching changes the active pane.
func (a *App) SyncFocusWithActivePane() {
	ws := a.mgr.ActiveWorkspace()
	if ws == nil {
		return
	}
	p := ws.ActivePane()
	if p == nil {
		return
	}
	switch p.Kind {
	case core.PaneAgent:
		a.focus = FocusAgentInput
	case core.PaneTerminal:
		a.focus = FocusTerminal
	case core.PaneDiff:
		a.focus = FocusDiff
	case core.PaneFiles:
		a.focus = FocusFiles
	case core.PaneConfig:
		a.focus = FocusConfig
	}
}

func (a *App) agentView(paneID int) *agentPaneView {
	v, ok := a.agentViews[paneID]
	if !ok {
		v = newAgentPaneView()
		a.agentViews[paneID] = v
	}
	return v
}

func (a *App) diffView(paneID int) *diffPaneView {
	v, ok := a.diffViews[paneID]
	if !ok {
		v = &diffPaneView{}
		a.diffViews[paneID] = v
	}
	return v
}

func (a *App) filesView(paneID int) *filesPaneView {
	v, ok := a.filesViews[paneID]
	if !ok {
		v = newFilesPaneView()
		a.filesViews[paneID] = v
	}
	return v
}

// Run runs the foreground interactive TUI loop until the user quits.
func (a *App) Run(ctx context.Context) error {
	if a.screen == nil {
		scr, err := tcell.NewScreen()
		if err != nil {
			return err
		}
		if err := scr.Init(); err != nil {
			return err
		}
		if a.cfg.MouseCapture {
			scr.EnableMouse()
		}
		scr.EnablePaste()
		a.screen = scr
		defer scr.Fini()
	}

	evCh := make(chan tcell.Event, 64)
	stopPoll := make(chan struct{})
	go pollScreenEvents(a.screen, evCh, stopPoll)
	defer close(stopPoll)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	reloadSigCh := make(chan os.Signal, 1)
	if sigs := reloadSignals(); len(sigs) > 0 {
		signal.Notify(reloadSigCh, sigs...)
		defer signal.Stop(reloadSigCh)
	}

	const frameMinInterval = time.Second / 30
	frameTimer := time.NewTimer(time.Hour)
	if !frameTimer.Stop() {
		select {
		case <-frameTimer.C:
		default:
		}
	}
	defer frameTimer.Stop()
	framePending := false
	lastDraw := time.Time{}

	animTimer := time.NewTimer(time.Hour)
	if !animTimer.Stop() {
		select {
		case <-animTimer.C:
		default:
		}
	}
	defer animTimer.Stop()
	animArmed := false

	syncTimers := func() {
		stats := a.mgr.GlobalStats()
		needAnim := stats.RunningAgents > 0 || a.toast != ""
		if needAnim && !animArmed {
			animTimer.Reset(80 * time.Millisecond)
			animArmed = true
		}
	}
	drawNow := func() {
		if framePending {
			if !frameTimer.Stop() {
				select {
				case <-frameTimer.C:
				default:
				}
			}
			framePending = false
		}
		select {
		case <-a.notifyCh:
		default:
		}
		a.Draw()
		lastDraw = time.Now()
		syncTimers()
	}

	drawNow()
	for !a.quitFlag {
		select {
		case <-ctx.Done():
			return nil
		case <-sigCh:
			return nil
		case <-reloadSigCh:
			a.reloadConfig(true)
			drawNow()
		case <-a.quitCh:
			return nil
		case fn := <-a.postCh:
			fn()
			drawNow()
		case ev, ok := <-evCh:
			if !ok {
				return nil
			}
			a.HandleEvent(ev)
			drawNow()
		case <-a.notifyCh:
			if wait := frameMinInterval - time.Since(lastDraw); wait <= 0 {
				drawNow()
			} else if !framePending {
				frameTimer.Reset(wait)
				framePending = true
			}
		case <-frameTimer.C:
			framePending = false
			drawNow()
		case <-animTimer.C:
			animArmed = false
			stats := a.mgr.GlobalStats()
			needDraw := false
			if stats.RunningAgents > 0 {
				a.animFrame++
				needDraw = true
			}
			if a.toast != "" && time.Now().After(a.toastUntil) {
				a.toast = ""
				needDraw = true
			}
			if needDraw {
				drawNow()
			} else {
				syncTimers()
			}
		}
	}
	return nil
}

// RunDaemon runs the workbench attached to a background daemon.Server, supporting
// headless startup, seamless client attach/detach, and live `dodo mux` control RPCs.
func (a *App) RunDaemon(ctx context.Context) error {
	if a.daemon == nil {
		return a.Run(ctx)
	}
	a.daemon.SetControlHandler(a.mgr.HandleControlRPC)
	a.daemon.SetSubscribeHandler(a.mgr.HandleSubscribeRPC)
	a.daemon.SetShutdownHandlerWithOptions(func(force, idleOnly bool, _ time.Duration) error {
		stats := a.mgr.GlobalStats()
		if idleOnly && !force {
			a.screenMu.Lock()
			attached := a.screen != nil
			a.screenMu.Unlock()
			if attached || stats.RunningAgents > 0 || stats.Terminals > 0 {
				return &daemon.ShutdownRefusedError{Message: "daemon has active session, agents, or terminals"}
			}
		}
		a.RequestQuit()
		return nil
	})
	a.updateDaemonState(false)

	var evCh chan tcell.Event
	var stopPoll chan struct{}

	detachScreen := func(reason string) {
		if stopPoll != nil {
			close(stopPoll)
			stopPoll = nil
			evCh = nil
		}
		a.screenMu.Lock()
		scr := a.screen
		rtty := a.remoteTTY
		a.screen = nil
		a.remoteTTY = nil
		a.screenMu.Unlock()
		if scr != nil {
			scr.Fini()
		}
		if rtty != nil {
			rtty.SetDetachNotice(reason, "", 0)
			_ = rtty.Close()
		}
		a.updateDaemonState(false)
	}

	attachScreen := func(conn daemon.AttachConnection) {
		detachScreen(daemon.DetachTakeover)
		if conn.Screen == nil {
			return
		}
		if a.cfg.MouseCapture {
			conn.Screen.EnableMouse()
		}
		conn.Screen.EnablePaste()
		a.screenMu.Lock()
		a.screen = conn.Screen
		a.remoteTTY = conn.RemoteTTY
		a.screenMu.Unlock()

		evCh = make(chan tcell.Event, 64)
		stopPoll = make(chan struct{})
		go pollScreenEvents(conn.Screen, evCh, stopPoll)
		a.updateDaemonState(true)
		a.Draw()
	}

	reloadSigCh := make(chan os.Signal, 1)
	if sigs := reloadSignals(); len(sigs) > 0 {
		signal.Notify(reloadSigCh, sigs...)
		defer signal.Stop(reloadSigCh)
	}

	const frameMinInterval = time.Second / 30
	frameTimer := time.NewTimer(time.Hour)
	if !frameTimer.Stop() {
		select {
		case <-frameTimer.C:
		default:
		}
	}
	defer frameTimer.Stop()
	framePending := false
	lastDraw := time.Time{}

	animTimer := time.NewTimer(time.Hour)
	if !animTimer.Stop() {
		select {
		case <-animTimer.C:
		default:
		}
	}
	defer animTimer.Stop()
	animArmed := false
	defer detachScreen(daemon.DetachShutdown)

	syncTimers := func() {
		if a.screen == nil {
			return
		}
		stats := a.mgr.GlobalStats()
		if (stats.RunningAgents > 0 || a.toast != "") && !animArmed {
			animTimer.Reset(100 * time.Millisecond)
			animArmed = true
		}
	}
	drawNow := func() {
		if framePending {
			if !frameTimer.Stop() {
				select {
				case <-frameTimer.C:
				default:
				}
			}
			framePending = false
		}
		select {
		case <-a.notifyCh:
		default:
		}
		a.Draw()
		lastDraw = time.Now()
		syncTimers()
	}

	for !a.quitFlag {
		select {
		case <-ctx.Done():
			return nil
		case <-a.daemon.ShutdownCh():
			return nil
		case <-a.quitCh:
			return nil
		case conn := <-a.daemon.AttachCh():
			attachScreen(conn)
			lastDraw = time.Now()
			syncTimers()
		case <-a.daemon.ReloadCh():
			a.reloadConfig(false)
			drawNow()
		case <-reloadSigCh:
			a.reloadConfig(true)
			drawNow()
		case fn := <-a.postCh:
			fn()
			drawNow()
		case ev, ok := <-evCh:
			if !ok {
				detachScreen(daemon.DetachDisconnect)
				continue
			}
			a.HandleEvent(ev)
			if a.detachReq {
				a.detachReq = false
				detachScreen(daemon.DetachBackground)
				continue
			}
			drawNow()
		case <-a.notifyCh:
			a.updateDaemonState(a.screen != nil)
			if a.screen == nil {
				continue
			}
			if wait := frameMinInterval - time.Since(lastDraw); wait <= 0 {
				drawNow()
			} else if !framePending {
				frameTimer.Reset(wait)
				framePending = true
			}
		case <-frameTimer.C:
			framePending = false
			a.updateDaemonState(a.screen != nil)
			drawNow()
		case <-animTimer.C:
			animArmed = false
			if a.screen == nil {
				continue
			}
			stats := a.mgr.GlobalStats()
			needDraw := false
			if stats.RunningAgents > 0 {
				a.animFrame++
				needDraw = true
			}
			if a.toast != "" && time.Now().After(a.toastUntil) {
				a.toast = ""
				needDraw = true
			}
			if needDraw {
				drawNow()
			} else {
				syncTimers()
			}
		}
	}
	return nil
}

func (a *App) updateDaemonState(attached bool) {
	if a.daemon == nil {
		return
	}
	g := a.mgr.GlobalStats()
	a.daemon.UpdateState(daemon.StateSnapshot{
		Root:               a.mgr.Root(),
		Attached:           attached,
		Terminals:          g.Terminals,
		ActiveAgents:       g.ActiveAgents,
		PendingPermissions: g.PendingPermissions,
		PendingReviews:     g.PendingReviews,
		WorkspaceMode:      "ade",
		ActiveLanes:        g.Workspaces,
		RunningLanes:       g.RunningAgents,
	})
}

func pollScreenEvents(scr tcell.Screen, out chan<- tcell.Event, stop <-chan struct{}) {
	defer close(out)
	for {
		ev := <-scr.EventQ()
		if ev == nil {
			return
		}
		select {
		case out <- ev:
		case <-stop:
			return
		}
	}
}

// Draw renders the entire frame cleanly from top to bottom.
func (a *App) Draw() {
	if a.screen == nil {
		return
	}
	a.syncInboxNotice()
	a.reconcileFocus()
	w, h := a.screen.Size()
	a.clicks = a.clicks[:0]
	a.screen.Fill(' ', a.styles.Base)
	a.screen.HideCursor()

	if w < 28 || h < 8 {
		a.put(1, 0, max(0, w-2), "◆ dodo — enlarge terminal", a.styles.Accent.Bold(true))
		a.screen.Show()
		return
	}

	bodyY := 1
	a.syncSidebarIndex()
	a.topBarRect = core.Rect{X: 0, Y: 0, W: w, H: 1}
	a.bottomBarRect = core.Rect{X: 0, Y: h - 1, W: w, H: 1}
	bodyH := h - bodyY - 1

	sideW := 0
	a.sidebarDivider = core.Rect{}
	if a.sidebarOpen && (w >= 88 || a.sidebarManual) {
		maxW := sidebarMaxForScreen(w)
		minW := min(sidebarMinWidth, maxW)
		want := a.sidebarWidth
		if want <= 0 {
			want = min(sidebarDefaultWidth, max(8, w/4))
		}
		sideW = max(minW, min(maxW, want))
	}
	if sideW > 0 {
		a.sidebarRect = core.Rect{X: 0, Y: bodyY, W: sideW, H: bodyH}
		a.sidebarDivider = core.Rect{X: sideW, Y: bodyY, W: 1, H: bodyH}
		a.canvasRect = core.Rect{X: sideW + 1, Y: bodyY, W: w - sideW - 1, H: bodyH}
	} else {
		a.sidebarRect = core.Rect{}
		a.canvasRect = core.Rect{X: 0, Y: bodyY, W: w, H: bodyH}
		if a.focus == FocusSidebar {
			a.SyncFocusWithActivePane()
		}
	}

	a.drawTopBar()
	if sideW > 0 {
		a.drawSidebar()
		// Crisp draggable vertical divider between sidebar and canvas
		g := a.glyphs()
		divGlyph, divSt := g.v, a.styles.Border
		if a.dragSidebar {
			divGlyph, divSt = g.focusV, a.styles.BorderFocus.Bold(true)
		}
		for y := bodyY; y < h-1; y++ {
			a.put(sideW, y, 1, divGlyph, divSt)
		}
	}
	a.drawCanvas()
	a.drawBottomBar()

	if a.modal != nil {
		a.drawModal(w, h)
	}

	a.screen.Show()
	a.pruneClosedPaneViews()
}

// pruneClosedPaneViews drops cached view state for panes that no longer exist
// in any workspace so long-running daemons do not retain stale transcript caches.
func (a *App) pruneClosedPaneViews() {
	if len(a.agentViews)+len(a.diffViews)+len(a.filesViews)+len(a.configViews) == 0 {
		return
	}
	live := make(map[int]struct{})
	for _, ws := range a.mgr.Workspaces() {
		for id := range ws.Panes {
			live[id] = struct{}{}
		}
	}
	for id := range a.agentViews {
		if _, ok := live[id]; !ok {
			delete(a.agentViews, id)
		}
	}
	for id := range a.diffViews {
		if _, ok := live[id]; !ok {
			delete(a.diffViews, id)
		}
	}
	for id := range a.filesViews {
		if _, ok := live[id]; !ok {
			delete(a.filesViews, id)
		}
	}
	for id := range a.configViews {
		if _, ok := live[id]; !ok {
			delete(a.configViews, id)
		}
	}
}

// syncSidebarIndex keeps the sidebar cursor on the active tab (when expanded)
// or active workspace unless the user is browsing the sidebar.
func (a *App) syncSidebarIndex() {
	if a.focus == FocusSidebar {
		return
	}
	entries := a.sidebarEntries()
	fallbackWS := -1
	for i, e := range entries {
		if e.isTab && e.ws.Active && e.tab.Active {
			a.sidebarIdx = i
			return
		}
		if !e.isTab && e.ws.Active {
			fallbackWS = i
		}
	}
	if fallbackWS >= 0 {
		a.sidebarIdx = fallbackWS
	}
}

// reconcileFocus keeps a.focus aligned with the active pane whenever a pane is
// closed asynchronously (e.g. shell exit or `dodo mux kill-pane`).
func (a *App) reconcileFocus() {
	if a.focus == FocusSidebar {
		return
	}
	ws := a.mgr.ActiveWorkspace()
	if ws == nil {
		return
	}
	p := ws.ActivePane()
	if p == nil {
		return
	}
	switch p.Kind {
	case core.PaneAgent:
		if a.focus != FocusAgentInput && a.focus != FocusAgentLog {
			a.focus = FocusAgentInput
		}
	case core.PaneTerminal:
		a.focus = FocusTerminal
	case core.PaneDiff:
		a.focus = FocusDiff
	case core.PaneFiles:
		a.focus = FocusFiles
	case core.PaneConfig:
		a.focus = FocusConfig
	}
}

func (a *App) registerClick(r core.Rect, fn func()) {
	if r.W > 0 && r.H > 0 && fn != nil {
		a.clicks = append(a.clicks, clickTarget{rect: r, fn: fn})
	}
}

func (a *App) drawCanvas() {
	ws := a.mgr.ActiveWorkspace()
	if ws == nil || ws.Layout == nil {
		return
	}
	rects, divs := ws.Layout.Layout(a.canvasRect, ws.ZoomedPaneID)
	a.dividers = divs

	// Draw split dividers
	g := a.glyphs()
	for _, d := range divs {
		if d.Axis == core.SplitHorizontal {
			for y := d.Rect.Y; y < d.Rect.Y+d.Rect.H; y++ {
				a.put(d.Rect.X, y, 1, g.v, a.styles.Border)
			}
		} else {
			a.put(d.Rect.X, d.Rect.Y, d.Rect.W, strings.Repeat(g.h, d.Rect.W), a.styles.Border)
		}
	}

	// Refresh mouse hitboxes for all panes, including those hidden by zoom.
	for id, p := range ws.Panes {
		if p == nil {
			continue
		}
		r, visible := rects[id]
		p.Rect = r
		if !visible {
			continue
		}
		focused := ws.ActivePaneID == id && a.focus != FocusSidebar && a.modal == nil
		switch p.Kind {
		case core.PaneAgent:
			a.drawAgentPane(ws, p, r, focused)
		case core.PaneTerminal:
			a.drawTerminalPane(ws, p, r, focused)
		case core.PaneDiff:
			a.drawDiffPane(ws, p, r, focused)
		case core.PaneFiles:
			a.drawFilesPane(ws, p, r, focused)
		case core.PaneConfig:
			a.drawConfigPane(ws, p, r, focused)
		}
	}
}
