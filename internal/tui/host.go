package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/sourcekris/ggClaim/internal/store"
)

type activeTab int

const (
	tabOverview activeTab = iota
	tabFreeGames
	tabAccounts
	tabHistory
	tabSchedule
	tabLogs
	tabCount
)

type sectionDef struct {
	key   string
	tab   activeTab
	name  string
	label string
	about string
}

var mainSections = []sectionDef{
	{"F1", tabFreeGames, "Free Games", "F1 Free Games", "Browse current & upcoming offers and claim now"},
	{"F2", tabAccounts, "Accounts", "F2 Accounts", "Epic & GOG sessions, login, DPAPI vault & newsletters"},
	{"F3", tabHistory, "History", "F3 History", "Claimed games archive, statuses & JSON export"},
	{"F4", tabSchedule, "Schedule", "F4 Schedule", "Built-in scheduler, Win11 System Tray & Toast alerts"},
	{"F5", tabLogs, "Live Log", "F5 Live Log", "Real-time claimer, browser & tray activity stream"},
}

// Async BubbleTea messages.
type snapshotLoadedMsg struct {
	snap Snapshot
	err  error
}

type gamesRefreshedMsg struct {
	games []store.Game
	err   error
}

type sessionsCheckedMsg struct {
	sessions []store.SessionState
	err      error
}

type loginDoneMsg struct {
	session store.SessionState
	err     error
}

type claimOneDoneMsg struct {
	res store.ClaimResult
	err error
}

type claimAllDoneMsg struct {
	results []store.ClaimResult
	err     error
}

type actionResultMsg struct {
	status string
	err    error
	snap   *Snapshot
	daemon *DaemonStatus
	sched  *ScheduleConfig
	cred   *CredentialSummary
}

type logEventMsg struct {
	ev store.LogEvent
	ok bool
}

type uiTickMsg time.Time
type copyAnimTickMsg struct{}

const (
	copyAnimInterval    = 40 * time.Millisecond
	copyAnimTotalFrames = 24 // ~0.95s snappy animation
)

type copyAnimState struct {
	active bool
	url    string
	frame  int
}

func copyAnimTickCmd() tea.Cmd {
	return tea.Tick(copyAnimInterval, func(time.Time) tea.Msg {
		return copyAnimTickMsg{}
	})
}

type hitRect struct {
	y, x0, x1 int
	index     int
}

// Host is the unified ggez-styled BubbleTea TUI model for ggClaim.
type Host struct {
	backend        Backend
	version        string
	tab            activeTab
	overviewCursor int
	showHelp       bool
	width          int
	height         int

	// Shared domain snapshot
	games          []store.Game
	sessions       []store.SessionState
	history        []store.ClaimRecord
	creds          map[store.StoreID]CredentialSummary
	schedule       ScheduleConfig
	daemon         DaemonStatus
	logs           []store.LogEvent
	totalLogs      int
	screenshotsDir string
	lastRefresh    time.Time

	// Busy indicator for async claim/refresh/login ops
	busy      bool
	busyLabel string
	busyFrame int

	// Clipboard copy animation state
	copyAnim copyAnimState

	// Tab-specific states
	fg    freeGamesState
	acc   accountsState
	hist  historyState
	sched scheduleState

	// Status footer
	statusLine string
	errLine    string

	// Startup splash state
	load loadingState
}

// NewHost builds a ready-to-render Host seeded with initial snapshot state.
func NewHost(backend Backend, snap Snapshot, version string) Host {
	h := Host{
		backend:    backend,
		version:    version,
		tab:        tabOverview,
		creds:      make(map[store.StoreID]CredentialSummary),
		fg:         newFreeGamesState(),
		acc:        newAccountsState(),
		hist:       newHistoryState(),
		sched:      newScheduleState(),
		statusLine: "Ready — press c to claim available games, 1-5/F1-F5 to open a section, or h for help",
	}
	h.applySnapshot(snap)
	return h
}

// RunHost runs the interactive BubbleTea program directly without the startup splash.
func RunHost(backend Backend, snap Snapshot, version string) error {
	p := tea.NewProgram(
		NewHost(backend, snap, version),
		tea.WithAltScreen(),
		tea.WithMouseCellMotion(),
	)
	_, err := p.Run()
	return err
}

func (h *Host) applySnapshot(s Snapshot) {
	if s.Games != nil {
		h.games = s.Games
		h.lastRefresh = time.Now()
	}
	if s.Sessions != nil {
		h.sessions = s.Sessions
	}
	if s.History != nil {
		h.history = s.History
	}
	if s.Creds != nil {
		h.creds = s.Creds
	}
	if s.Schedule.IntervalHours > 0 || s.Schedule.BrowserName != "" || s.Schedule.ToastNotifications || s.Schedule.GOGUnsubscribe {
		h.schedule = s.Schedule
	}
	h.daemon = s.Daemon
	if s.Screenshots != "" {
		h.screenshotsDir = s.Screenshots
	}
	if len(s.Logs) > 0 {
		h.logs = append([]store.LogEvent(nil), s.Logs...)
		if len(h.logs) > maxLogEntries {
			h.logs = h.logs[len(h.logs)-maxLogEntries:]
		}
		h.totalLogs = len(s.Logs)
	}
	h.fg.clampCursor(len(h.filteredGames()))
	h.hist.clampCursor(len(h.filteredHistory()))
}

func (h Host) Init() tea.Cmd {
	if h.load.active {
		return tea.Batch(loadingTickCmd(), waitStartupCmd(h.load.updates))
	}
	return h.startBackgroundCmds()
}

func (h Host) startBackgroundCmds() tea.Cmd {
	var cmds []tea.Cmd
	if h.backend != nil {
		if ch := h.backend.Events(); ch != nil {
			cmds = append(cmds, waitLogEventCmd(ch))
		}
	}
	cmds = append(cmds, uiTickCmd())
	return tea.Batch(cmds...)
}

func waitLogEventCmd(ch <-chan store.LogEvent) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		ev, ok := <-ch
		return logEventMsg{ev: ev, ok: ok}
	}
}

func uiTickCmd() tea.Cmd {
	return tea.Tick(250*time.Millisecond, func(t time.Time) tea.Msg {
		return uiTickMsg(t)
	})
}

func (h Host) capturesInput() bool {
	if h.showHelp {
		return false
	}
	if h.tab == tabAccounts && h.acc.editing {
		return true
	}
	if h.tab == tabHistory && h.hist.searching {
		return true
	}
	return false
}

func (h Host) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if h.load.active {
		return h.updateLoading(msg)
	}

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		h.width = msg.Width
		h.height = msg.Height
		return h, nil

	case uiTickMsg:
		if h.busy {
			h.busyFrame++
		}
		return h, uiTickCmd()

	case copyAnimTickMsg:
		if !h.copyAnim.active {
			return h, nil
		}
		h.copyAnim.frame++
		if h.copyAnim.frame >= copyAnimTotalFrames {
			h.copyAnim.active = false
			h.copyAnim.url = ""
			h.copyAnim.frame = 0
			return h, nil
		}
		return h, copyAnimTickCmd()

	case logEventMsg:
		if !msg.ok {
			return h, nil
		}
		h.recordLog(msg.ev)
		var next tea.Cmd
		if h.backend != nil {
			next = waitLogEventCmd(h.backend.Events())
		}
		return h, next

	case snapshotLoadedMsg:
		h.busy = false
		h.busyLabel = ""
		if msg.err != nil {
			h.errLine = msg.err.Error()
			return h, nil
		}
		h.errLine = ""
		h.applySnapshot(msg.snap)
		h.statusLine = fmt.Sprintf("Synced — %d free offer(s), %d history record(s)", h.availableCount(), len(h.history))
		return h, nil

	case gamesRefreshedMsg:
		h.busy = false
		h.busyLabel = ""
		if msg.err != nil {
			h.errLine = fmt.Sprintf("Refresh failed: %v", msg.err)
			return h, nil
		}
		h.errLine = ""
		h.games = msg.games
		h.lastRefresh = time.Now()
		h.fg.clampCursor(len(h.filteredGames()))
		h.statusLine = fmt.Sprintf("Refreshed — %d available now, %d upcoming", h.availableCount(), h.upcomingCount())
		return h, nil

	case sessionsCheckedMsg:
		h.busy = false
		h.busyLabel = ""
		if msg.err != nil {
			h.errLine = fmt.Sprintf("Session check failed: %v", msg.err)
			return h, nil
		}
		h.errLine = ""
		h.sessions = msg.sessions
		h.statusLine = "Verified Epic Games & GOG session status"
		return h, nil

	case loginDoneMsg:
		h.busy = false
		h.busyLabel = ""
		if msg.err != nil {
			h.errLine = fmt.Sprintf("%s login failed: %v", msg.session.Store.DisplayName(), msg.err)
			return h, nil
		}
		h.errLine = ""
		h.upsertSession(msg.session)
		if msg.session.LoggedIn {
			h.statusLine = fmt.Sprintf("%s signed in as %s", msg.session.Store.DisplayName(), msg.session.Username)
		} else {
			h.statusLine = fmt.Sprintf("%s login not completed", msg.session.Store.DisplayName())
		}
		return h, nil

	case claimOneDoneMsg:
		h.busy = false
		h.busyLabel = ""
		if msg.err != nil {
			h.errLine = fmt.Sprintf("Claim failed: %v", msg.err)
			return h, nil
		}
		h.errLine = ""
		h.applyClaimResult(msg.res)
		h.statusLine = fmt.Sprintf("%s (%s): %s", msg.res.Game.Title, msg.res.Game.Store.DisplayName(), msg.res.Message)
		return h, h.reloadSnapshotCmd()

	case claimAllDoneMsg:
		h.busy = false
		h.busyLabel = ""
		if msg.err != nil {
			h.errLine = fmt.Sprintf("Claim all failed: %v", msg.err)
			return h, nil
		}
		h.errLine = ""
		claimed, owned, failed := 0, 0, 0
		for _, r := range msg.results {
			h.applyClaimResult(r)
			switch r.Status {
			case store.StatusClaimed:
				claimed++
			case store.StatusInLibrary, store.StatusManual:
				owned++
			case store.StatusFailed, store.StatusCaptchaNeeded, store.StatusLoginRequired:
				failed++
			}
		}
		h.statusLine = fmt.Sprintf("Claim run finished — %d claimed, %d already owned, %d attention/failed", claimed, owned, failed)
		return h, h.reloadSnapshotCmd()

	case actionResultMsg:
		h.busy = false
		h.busyLabel = ""
		if msg.err != nil {
			h.errLine = msg.err.Error()
			return h, nil
		}
		h.errLine = ""
		if msg.snap != nil {
			h.applySnapshot(*msg.snap)
		}
		if msg.daemon != nil {
			h.daemon = *msg.daemon
		}
		if msg.sched != nil {
			h.schedule = *msg.sched
		}
		if msg.cred != nil {
			h.creds[msg.cred.Store] = *msg.cred
		}
		if msg.status != "" {
			h.statusLine = msg.status
		}
		return h, nil

	case tea.MouseMsg:
		return h.handleMouse(msg)

	case tea.KeyMsg:
		if msg.String() == "ctrl+c" {
			return h, tea.Quit
		}

		// Inline text/search capture takes precedence over global hotkeys.
		if h.capturesInput() {
			switch h.tab {
			case tabAccounts:
				return h.handleAccountEditKey(msg)
			case tabHistory:
				return h.handleHistorySearchKey(msg)
			}
		}

		// Help overlay mode.
		if h.showHelp {
			switch msg.String() {
			case "h", "?", "esc":
				h.showHelp = false
				return h, nil
			case "q":
				return h, tea.Quit
			case "tab":
				return h.switchTab((h.tab + 1) % tabCount)
			case "shift+tab":
				return h.switchTab((h.tab - 1 + tabCount) % tabCount)
			default:
				if t, ok := fKeyToTab(msg.String()); ok {
					return h.switchTab(t)
				}
			}
			return h, nil
		}

		// Global hotkeys.
		switch msg.String() {
		case "q":
			return h, tea.Quit
		case "h", "?":
			h.showHelp = true
			return h, nil
		case "esc":
			if h.tab != tabOverview {
				return h.switchTab(tabOverview)
			}
			return h, nil
		case "tab":
			return h.switchTab((h.tab + 1) % tabCount)
		case "shift+tab":
			return h.switchTab((h.tab - 1 + tabCount) % tabCount)
		default:
			if t, ok := fKeyToTab(msg.String()); ok {
				return h.switchTab(t)
			}
		}

		switch h.tab {
		case tabOverview:
			return h.updateOverviewKey(msg)
		case tabFreeGames:
			return h.updateFreeGamesKey(msg)
		case tabAccounts:
			return h.updateAccountsKey(msg)
		case tabHistory:
			return h.updateHistoryKey(msg)
		case tabSchedule:
			return h.updateScheduleKey(msg)
		case tabLogs:
			return h.updateLogsKey(msg)
		}
	}

	return h, nil
}

func fKeyToTab(k string) (activeTab, bool) {
	switch k {
	case "f1":
		return tabFreeGames, true
	case "f2":
		return tabAccounts, true
	case "f3":
		return tabHistory, true
	case "f4":
		return tabSchedule, true
	case "f5":
		return tabLogs, true
	default:
		return tabOverview, false
	}
}

func (h Host) switchTab(next activeTab) (tea.Model, tea.Cmd) {
	h.showHelp = false
	if next != h.tab {
		h.tab = next
		if !h.busy {
			h.errLine = ""
		}
	}
	return h, nil
}

func (h Host) updateOverviewKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		if h.overviewCursor > 0 {
			h.overviewCursor--
		} else {
			h.overviewCursor = len(mainSections) - 1
		}
		return h, nil
	case "down", "j":
		h.overviewCursor = (h.overviewCursor + 1) % len(mainSections)
		return h, nil
	case "enter", " ":
		return h.switchTab(mainSections[h.overviewCursor].tab)
	case "1", "2", "3", "4", "5":
		idx := int(msg.String()[0] - '1')
		if idx >= 0 && idx < len(mainSections) {
			h.overviewCursor = idx
			return h.switchTab(mainSections[idx].tab)
		}
	case "s", "right":
		h.fg.cycleFilter(1)
		h.fg.clampCursor(len(h.filteredGames()))
		return h, nil
	case "left":
		h.fg.cycleFilter(-1)
		h.fg.clampCursor(len(h.filteredGames()))
		return h, nil
	case "r":
		return h.triggerRefreshGames()
	case "c":
		return h.triggerClaimAll(h.fg.filter)
	case "m":
		return h.triggerSendToTray()
	case "b":
		return h.triggerOpenActionBrowser()
	}
	return h, nil
}

// --- Async Command Helpers ---

func (h Host) reloadSnapshotCmd() tea.Cmd {
	if h.backend == nil {
		return nil
	}
	b := h.backend
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		snap, err := b.Snapshot(ctx)
		return snapshotLoadedMsg{snap: snap, err: err}
	}
}

func (h Host) triggerRefreshGames() (tea.Model, tea.Cmd) {
	if h.backend == nil || h.busy {
		return h, nil
	}
	h.busy = true
	h.busyLabel = "Refreshing Epic Games & GOG freebies..."
	h.errLine = ""
	b := h.backend
	return h, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		games, err := b.RefreshFreeGames(ctx)
		return gamesRefreshedMsg{games: games, err: err}
	}
}

func (h Host) triggerClaimAll(filter store.StoreID) (tea.Model, tea.Cmd) {
	if h.backend == nil || h.busy {
		return h, nil
	}
	h.busy = true
	h.busyLabel = fmt.Sprintf("Claiming %s free games...", filter.DisplayName())
	h.errLine = ""
	b := h.backend
	dryRun := h.fg.dryRun
	showBrowser := h.fg.showBrowser
	return h, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		results, err := b.ClaimAll(ctx, filter, dryRun, showBrowser)
		return claimAllDoneMsg{results: results, err: err}
	}
}

func (h Host) triggerClaimGame(g store.Game) (tea.Model, tea.Cmd) {
	if h.backend == nil || h.busy {
		return h, nil
	}
	h.busy = true
	h.busyLabel = fmt.Sprintf("Claiming %s (%s)...", truncateText(g.Title, 32), g.Store.DisplayName())
	h.errLine = ""
	b := h.backend
	dryRun := h.fg.dryRun
	showBrowser := h.fg.showBrowser
	return h, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		res, err := b.ClaimGame(ctx, g, dryRun, showBrowser)
		return claimOneDoneMsg{res: res, err: err}
	}
}

func (h Host) triggerSendToTray() (tea.Model, tea.Cmd) {
	if h.backend == nil || h.busy {
		return h, nil
	}
	if h.daemon.Running {
		return h, tea.Quit
	}
	h.busy = true
	h.busyLabel = "Starting Windows 11 System Tray daemon..."
	b := h.backend
	return h, func() tea.Msg {
		st, err := b.StartTrayDaemon()
		if err != nil {
			return actionResultMsg{err: fmt.Errorf("start tray daemon: %w", err)}
		}
		return actionResultMsg{
			daemon: &st,
			status: "System Tray daemon started — you can press q to close the terminal safely",
		}
	}
}

func (h Host) triggerOpenActionBrowser() (tea.Model, tea.Cmd) {
	if h.backend == nil {
		return h, nil
	}
	var targetStore store.StoreID
	var targetURL string
	if h.daemon.PendingAction != nil {
		targetStore = h.daemon.PendingAction.Store
		targetURL = h.daemon.PendingAction.URL
	} else {
		for _, s := range h.sessions {
			if s.NeedsAction {
				targetStore = s.Store
				targetURL = s.ActionURL
				break
			}
		}
	}
	if targetStore == "" {
		h.statusLine = "No pending login or captcha actions"
		return h, nil
	}
	b := h.backend
	h.statusLine = fmt.Sprintf("Opening visible browser for %s verification...", targetStore.DisplayName())
	return h, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		err := b.OpenBrowserForAction(ctx, targetStore, targetURL)
		if err != nil {
			return actionResultMsg{err: err}
		}
		return actionResultMsg{status: fmt.Sprintf("Browser handoff completed for %s", targetStore.DisplayName())}
	}
}

func (h Host) triggerCopyURL(u string) (tea.Model, tea.Cmd) {
	u = strings.TrimSpace(u)
	if u == "" {
		return h, nil
	}
	if err := clipboardWriter(u); err != nil {
		h.errLine = fmt.Sprintf("Clipboard copy failed: %v", err)
		return h, nil
	}
	h.errLine = ""
	h.copyAnim = copyAnimState{
		active: true,
		url:    u,
		frame:  0,
	}
	return h, copyAnimTickCmd()
}

func (h Host) renderClickableURL(rawURL string, maxURLW int) string {
	disp := truncateText(rawURL, maxURLW)
	if h.copyAnim.active && h.copyAnim.url == rawURL {
		if h.copyAnim.frame < 6 {
			// Sweep bright emerald highlight rapidly across the URL text.
			r := []rune(disp)
			sweep := (h.copyAnim.frame + 1) * len(r) / 6
			if sweep > len(r) {
				sweep = len(r)
			}
			lit := styleURLFlash.Render(string(r[:sweep]))
			rest := styleURL.Render(string(r[sweep:]))
			return "  " + styleDim.Render("URL: ") + lit + rest + "  " + styleOK.Render("✓ Copied!")
		}
		return "  " + styleDim.Render("URL: ") + styleURLFlash.Render(disp) + "  " + styleChipActive.Render("✓ COPIED")
	}
	return "  " + styleDim.Render("URL: ") + styleURL.Render(disp)
}

func (h Host) renderCopyAnimBanner(maxW int) string {
	f := h.copyAnim.frame
	// Badge shimmer + smooth fade-out in final 6 frames.
	var badge string
	var textStyle lipgloss.Style
	switch {
	case f < 3:
		glyphs := []string{"▒", "▓", "✦"}
		badge = styleChipActive.Render(glyphs[f] + " COPIED")
		textStyle = styleOK
	case f < copyAnimTotalFrames-5:
		glyph := "✓"
		if f%5 < 2 {
			glyph = "✦"
		}
		badge = styleChipActive.Render(glyph + " COPIED")
		textStyle = styleTitle
	default:
		// Smooth fade from emerald -> sky -> soft footer blue.
		rem := copyAnimTotalFrames - f
		switch {
		case rem >= 3:
			badge = styleOK.Render("✓ COPIED")
			textStyle = styleAccent
		default:
			badge = styleStatusOK.Render("✓ COPIED")
			textStyle = styleStatusOK
		}
	}

	// Compact shrinking bar (8 cells) showing animation lifetime.
	const barW = 8
	leftCells := ((copyAnimTotalFrames - f) * barW) / copyAnimTotalFrames
	if leftCells < 0 {
		leftCells = 0
	}
	if leftCells > barW {
		leftCells = barW
	}
	bar := styleOK.Render(strings.Repeat("▰", leftCells)) + styleDim.Render(strings.Repeat("▱", barW-leftCells))

	prefix := badge + " " + textStyle.Render("Copied URL to clipboard") + " " + bar
	remW := maxW - lipgloss.Width(prefix) - 3
	if remW >= 16 && h.copyAnim.url != "" {
		return prefix + "  " + styleDim.Render(truncateText(h.copyAnim.url, remW))
	}
	return prefix
}

// --- State Query Helpers ---

func (h Host) sessionFor(id store.StoreID) store.SessionState {
	for _, s := range h.sessions {
		if s.Store == id {
			return s
		}
	}
	return store.SessionState{Store: id, StoreName: id.DisplayName()}
}

func (h *Host) upsertSession(st store.SessionState) {
	for i := range h.sessions {
		if h.sessions[i].Store == st.Store {
			h.sessions[i] = st
			return
		}
	}
	h.sessions = append(h.sessions, st)
}

func (h *Host) applyClaimResult(res store.ClaimResult) {
	for i := range h.games {
		if h.games[i].Store == res.Game.Store && (h.games[i].ID == res.Game.ID || h.games[i].Title == res.Game.Title) {
			h.games[i].Status = res.Status
			if res.Message != "" {
				h.games[i].Note = res.Message
			}
			break
		}
	}
}

func (h Host) availableCount() int {
	n := 0
	for _, g := range h.games {
		if !g.Upcoming && (g.Status == store.StatusAvailable || g.Status == store.StatusCaptchaNeeded || g.Status == store.StatusLoginRequired) {
			n++
		}
	}
	return n
}

func (h Host) upcomingCount() int {
	n := 0
	for _, g := range h.games {
		if g.Upcoming || g.Status == store.StatusUpcoming {
			n++
		}
	}
	return n
}

func (h Host) claimedCount() int {
	n := 0
	for _, r := range h.history {
		if r.Status == store.StatusClaimed || r.Status == store.StatusManual {
			n++
		}
	}
	return n
}

func (h Host) storeFreeSummary(id store.StoreID) (avail, upcoming int) {
	for _, g := range h.games {
		if g.Store != id {
			continue
		}
		if g.Upcoming || g.Status == store.StatusUpcoming {
			upcoming++
		} else if g.Status == store.StatusAvailable || g.Status == store.StatusCaptchaNeeded || g.Status == store.StatusLoginRequired {
			avail++
		}
	}
	return avail, upcoming
}

func (h Host) hasPendingAction() bool {
	if h.daemon.PendingAction != nil {
		return true
	}
	for _, s := range h.sessions {
		if s.NeedsAction {
			return true
		}
	}
	return false
}

// --- Rendering ---

func (h Host) renderSidebar(innerHeight int) string {
	var top strings.Builder
	top.WriteString(styleLogoTop.Render(logoLine1) + "\n")
	top.WriteString(styleLogoMid.Render(logoLine2) + "\n")
	top.WriteString(styleLogoBot.Render(logoLine3) + "\n")
	top.WriteString(styleTitle.Render(" Free game claimer") + "\n")
	meta := "Win11 • Epic + GOG"
	if h.daemon.Running {
		meta = "Win11 • Tray Active"
	}
	top.WriteString(styleMeta.Render(" "+truncateText(meta, sidebarInnerW-1)) + "\n")
	top.WriteString(styleDim.Render(strings.Repeat("─", sidebarInnerW)) + "\n")

	if h.tab == tabOverview {
		top.WriteString(styleTabActive.Render("▸ Overview"))
	} else {
		top.WriteString(styleTabInactive.Render("  Overview"))
	}

	avail := h.availableCount()
	for _, sec := range mainSections {
		top.WriteByte('\n')
		lbl := sec.label
		if sec.tab == tabFreeGames && avail > 0 {
			lbl = fmt.Sprintf("F1 Free Games (%d)", avail)
		} else if sec.tab == tabLogs && h.totalLogs > 0 {
			lbl = fmt.Sprintf("F5 Live Log (%d)", h.totalLogs)
		}
		if h.tab == sec.tab {
			top.WriteString(styleTabActive.Render("▸ " + truncateText(lbl, sidebarInnerW-4)))
		} else {
			top.WriteString(styleTabInactive.Render("  " + truncateText(lbl, sidebarInnerW-4)))
		}
	}

	epicSess := h.sessionFor(store.StoreEpic)
	gogSess := h.sessionFor(store.StoreGOG)

	formatSess := func(s store.SessionState) string {
		if s.NeedsAction {
			return styleWarn.Render("Action Needed")
		}
		if s.LoggedIn {
			if s.Username != "" {
				return styleOK.Render(truncateText(s.Username, 18))
			}
			return styleOK.Render("Signed In")
		}
		return styleWarn.Render("Not Signed In")
	}

	freeVal := styleDim.Render("None right now")
	if avail > 0 {
		freeVal = styleOK.Render(fmt.Sprintf("%d Ready", avail))
	} else if up := h.upcomingCount(); up > 0 {
		freeVal = styleStatusOK.Render(fmt.Sprintf("%d Upcoming", up))
	}

	trayVal := styleDim.Render("Standalone")
	if h.daemon.Running {
		if h.daemon.Paused {
			trayVal = styleWarn.Render("Tray Paused")
		} else if !h.daemon.NextRun.IsZero() {
			trayVal = styleOK.Render("Next " + formatCountdown(h.daemon.NextRun))
		} else {
			trayVal = styleOK.Render("Tray Active")
		}
	}

	var bottom strings.Builder
	bottom.WriteString(styleDim.Render(strings.Repeat("─", sidebarInnerW)) + "\n")
	bottom.WriteString(styleMeta.Render("Epic: ") + formatSess(epicSess) + "\n")
	bottom.WriteString(styleMeta.Render("GOG:  ") + formatSess(gogSess) + "\n")
	bottom.WriteString(styleMeta.Render("Free: ") + freeVal + "\n")
	bottom.WriteString(styleMeta.Render("Tray: ") + trayVal)

	topStr := top.String()
	botStr := bottom.String()
	used := lipgloss.Height(topStr) + lipgloss.Height(botStr)
	newlines := 1
	if innerHeight > used {
		newlines = innerHeight - used + 1
	}
	content := topStr + strings.Repeat("\n", newlines) + botStr
	return styleSidebar.Height(innerHeight).Render(content)
}

type overviewGeometry struct {
	chipY         int
	chipHits      []hitRect
	sectionStartY int
}

func (h Host) overviewLayout() overviewGeometry {
	var g overviewGeometry
	g.chipY = 2 // line 0 = heading, line 1 = blank, line 2 = store chips
	prefix := "  " + styleTitle.Render("Stores") + " " + styleDim.Render("[s]:") + " "
	x := lipgloss.Width(prefix)
	filters := []struct {
		id    store.StoreID
		label string
	}{
		{store.StoreAll, "All"},
		{store.StoreEpic, "Epic Games"},
		{store.StoreGOG, "GOG.com"},
	}
	for i, f := range filters {
		chip := styleChip.Render(f.label)
		if h.fg.filter == f.id {
			chip = styleChipActive.Render(f.label)
		}
		cw := lipgloss.Width(chip)
		g.chipHits = append(g.chipHits, hitRect{y: g.chipY, x0: x, x1: x + cw, index: i})
		x += cw + 2
	}
	// line 2 chips, line 3 blank, lines 4..6 summaries (3 lines), line 7 blank (or +1 alert), line 8 "Sections" header
	y := 8
	if h.hasPendingAction() {
		y += 2
	}
	g.sectionStartY = y + 1
	return g
}

func (h Host) renderOverview(b *strings.Builder) {
	heading := styleTitle.Render("Welcome to ggClaim")
	if v := strings.TrimSpace(h.version); v != "" {
		if !strings.HasPrefix(v, "v") {
			v = "v" + v
		}
		heading += " " + styleLogoTop.Render(v)
	}
	b.WriteString(heading + "  " + styleMeta.Render("Windows 11 Epic Games & GOG freebie claimer") + "\n\n")

	// Filter chips row
	prefix := "  " + styleTitle.Render("Stores") + " " + styleDim.Render("[s]:") + " "
	var chips []string
	for _, item := range []struct {
		id    store.StoreID
		label string
	}{
		{store.StoreAll, "All"},
		{store.StoreEpic, "Epic Games"},
		{store.StoreGOG, "GOG.com"},
	} {
		if h.fg.filter == item.id {
			chips = append(chips, styleChipActive.Render(item.label))
		} else {
			chips = append(chips, styleChip.Render(item.label))
		}
	}
	b.WriteString(prefix + strings.Join(chips, "  ") + "\n\n")

	// Live summary lines
	epicS := h.sessionFor(store.StoreEpic)
	gogS := h.sessionFor(store.StoreGOG)
	epicAvail, epicUp := h.storeFreeSummary(store.StoreEpic)
	gogAvail, _ := h.storeFreeSummary(store.StoreGOG)

	epicAuth := "Not signed in"
	if epicS.LoggedIn {
		epicAuth = "Signed in (" + fallbackText(epicS.Username, "active") + ")"
	}
	gogAuth := "Not signed in"
	if gogS.LoggedIn {
		gogAuth = "Signed in (" + fallbackText(gogS.Username, "active") + ")"
	}

	b.WriteString(styleMeta.Render(fmt.Sprintf("  Epic Games:  %s • %d Free Now, %d Upcoming", epicAuth, epicAvail, epicUp)) + "\n")
	gogOfferText := "No active giveaway"
	if gogAvail > 0 {
		gogOfferText = fmt.Sprintf("%d Active Giveaway", gogAvail)
	}
	b.WriteString(styleMeta.Render(fmt.Sprintf("  GOG.com:     %s • %s", gogAuth, gogOfferText)) + "\n")
	schedSummary := "Standalone (press m to run in tray)"
	if h.daemon.Running {
		if h.daemon.Paused {
			schedSummary = "Tray daemon paused"
		} else {
			schedSummary = fmt.Sprintf("Tray running • Next check in %s", formatCountdown(h.daemon.NextRun))
		}
	}
	b.WriteString(styleMeta.Render(fmt.Sprintf("  Background:  %s • %d claimed all-time", schedSummary, h.claimedCount())) + "\n\n")

	if h.hasPendingAction() {
		msg := "Manual browser verification required (press b to open browser)"
		if h.daemon.PendingAction != nil && h.daemon.PendingAction.Message != "" {
			msg = h.daemon.PendingAction.Message + " (press b to open browser)"
		}
		b.WriteString("  " + styleChipWarn.Render("ACTION NEEDED") + " " + styleWarn.Render(truncateText(msg, 60)) + "\n\n")
	}

	b.WriteString(styleTitle.Render("  Sections") + "  " +
		styleDim.Render("(press 1-5, F1-F5, click, or ↑/↓ + Enter)") + "\n")

	for i, item := range mainSections {
		cursor := "  "
		nameStyle := styleMeta
		if i == h.overviewCursor {
			cursor = styleCursor.Render("▸ ")
			nameStyle = styleTitle
		}
		keyBadge := styleOK.Render(fmt.Sprintf("[%s]", item.key))
		b.WriteString(fmt.Sprintf("  %s%s %-11s  %s\n",
			cursor,
			keyBadge,
			nameStyle.Render(fmt.Sprintf("%-11s", item.name)),
			styleDim.Render(item.about),
		))
	}

	b.WriteByte('\n')
	b.WriteString(styleMeta.Render("  Pure Go • System Chrome/Edge • DPAPI vault • Win11 Tray & Toasts") + "\n")
}

func (h Host) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	isClick := msg.Action == tea.MouseActionPress &&
		(msg.Button == tea.MouseButtonLeft || msg.Button == tea.MouseButtonRight)
	isWheel := msg.Button == tea.MouseButtonWheelUp || msg.Button == tea.MouseButtonWheelDown

	// 1. Sidebar clicks (x in 0..sidebarOuterW-1).
	if isClick && msg.X >= 0 && msg.X < sidebarOuterW {
		// Inside sidebar: row 0 = border, rows 1..3 = logo, row 4 = title, row 5 = meta, row 6 = divider, row 7 = Overview, rows 8..12 = F1..F5
		const navStartY = 7
		if msg.Y == navStartY {
			return h.switchTab(tabOverview)
		}
		idx := msg.Y - (navStartY + 1)
		if idx >= 0 && idx < len(mainSections) {
			return h.switchTab(mainSections[idx].tab)
		}
		return h, nil
	}

	// 2. Help overlay click inside main card closes help.
	if h.showHelp {
		if isClick && msg.X >= mainCardX {
			h.showHelp = false
		}
		return h, nil
	}

	// 3. Bottom hint bar click near right side toggles help.
	if isClick && h.height > 0 && msg.Y == h.height-1 {
		if msg.X >= 40 {
			h.showHelp = !h.showHelp
		}
		return h, nil
	}

	// 4. Translate coordinates relative to main card content origin.
	if msg.X < mainCardX {
		return h, nil
	}
	rel := msg
	rel.X = msg.X - mainContentX
	rel.Y = msg.Y - mainContentY

	// 5. Tab-specific mouse handling.
	switch h.tab {
	case tabOverview:
		if !isClick {
			return h, nil
		}
		geo := h.overviewLayout()
		for _, box := range geo.chipHits {
			if rel.Y == box.y && rel.X >= box.x0 && rel.X < box.x1 {
				filters := []store.StoreID{store.StoreAll, store.StoreEpic, store.StoreGOG}
				if box.index >= 0 && box.index < len(filters) {
					h.fg.filter = filters[box.index]
					h.fg.clampCursor(len(h.filteredGames()))
				}
				return h, nil
			}
		}
		secIdx := rel.Y - geo.sectionStartY
		if secIdx >= 0 && secIdx < len(mainSections) {
			h.overviewCursor = secIdx
			return h.switchTab(mainSections[secIdx].tab)
		}
		return h, nil

	case tabFreeGames:
		if isClick || isWheel {
			return h.handleFreeGamesMouse(rel)
		}
	case tabAccounts:
		if isClick || isWheel {
			return h.handleAccountsMouse(rel)
		}
	case tabHistory:
		if isClick || isWheel {
			return h.handleHistoryMouse(rel)
		}
	case tabSchedule:
		if isClick || isWheel {
			return h.handleScheduleMouse(rel)
		}
	}
	return h, nil
}

func (h Host) View() string {
	if h.load.active {
		return h.renderLoading()
	}

	var b strings.Builder
	if h.showHelp {
		h.renderHelp(&b)
	} else {
		switch h.tab {
		case tabOverview:
			h.renderOverview(&b)
		case tabFreeGames:
			h.renderFreeGames(&b)
		case tabAccounts:
			h.renderAccounts(&b)
		case tabHistory:
			h.renderHistory(&b)
		case tabSchedule:
			h.renderSchedule(&b)
		case tabLogs:
			h.renderLogs(&b)
		}
	}

	mainBody := strings.TrimRight(b.String(), "\n")
	maxStatusW := 76
	if h.width > sidebarOuterW+10 {
		maxStatusW = h.width - (sidebarOuterW + 7)
	}

	var statusFooter string
	switch {
	case h.copyAnim.active:
		statusFooter = h.renderCopyAnimBanner(maxStatusW)
	case h.busy:
		spin := spinnerFrames[h.busyFrame%len(spinnerFrames)]
		statusFooter = styleAccent.Render(spin+" ") + styleStatusOK.Render(truncateText(h.busyLabel, maxStatusW-2))
	case h.errLine != "":
		statusFooter = styleStatusErr.Render(truncateText("Error: "+h.errLine, maxStatusW))
	case h.statusLine != "":
		statusFooter = styleStatusOK.Render(truncateText(h.statusLine, maxStatusW))
	default:
		statusFooter = " "
	}

	const sidebarMinInnerH = 19
	mainMinInnerH := lipgloss.Height(mainBody) + 1 + lipgloss.Height(statusFooter)
	innerH := max(sidebarMinInnerH, mainMinInnerH)
	if h.height > 3 {
		if target := h.height - 3; target > innerH {
			innerH = target
		}
	}

	mainNewlines := innerH - lipgloss.Height(mainBody) - lipgloss.Height(statusFooter) + 1
	if mainNewlines < 2 {
		mainNewlines = 2
	}
	mainContent := mainBody + strings.Repeat("\n", mainNewlines) + statusFooter

	boxStyle := styleBox.Height(innerH)
	if h.width > 0 {
		// sidebarOuterW (32) + 1 spacer + 2 main borders = 35.
		if mainW := h.width - (sidebarOuterW + 3); mainW > lipgloss.Width(mainContent)+4 {
			boxStyle = boxStyle.Width(mainW)
		}
	}

	sidebar := h.renderSidebar(innerH)
	mainCard := boxStyle.Render(mainContent)
	body := lipgloss.JoinHorizontal(lipgloss.Top, sidebar, " ", mainCard)

	help := styleDim.Render(h.footerHint())
	return body + "\n" + help
}

func (h Host) footerHint() string {
	if h.showHelp {
		return " h / Esc close help • Tab/F1-F5 switch page • q quit"
	}
	switch h.tab {
	case tabOverview:
		return " c claim all • r refresh • m tray • 1-5/F1-F5 open • ↑/↓ select • h help • q quit"
	case tabFreeGames:
		return " ↑/↓ select • Enter claim • a claim all • s filter • d dry-run • v visible • o open • r refresh • h help"
	case tabAccounts:
		if h.acc.editing {
			return " Type value • Tab next field • Enter save DPAPI vault • Esc cancel"
		}
		return " ↑/↓ store • l browser login • v verify • e credentials • x clear creds • n GOG newsletter • h help"
	case tabHistory:
		if h.hist.searching {
			return " Type filter text • Backspace delete • Enter done • Esc clear"
		}
		return " ↑/↓ scroll • s filter • / search • o open • e export JSON • Esc overview • h help • q quit"
	case tabSchedule:
		return " ↑/↓ setting • ←/→ or Enter toggle • p pause/resume • m start/stop tray • t test toast • h help"
	case tabLogs:
		return " c clear log • s open screenshots • r refresh • Esc overview • h help • q quit"
	default:
		return " Tab/F1-F5 switch page • h help • q quit"
	}
}

func fallbackText(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}
