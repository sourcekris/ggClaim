package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/sourcekris/ggClaim/internal/browser"
	"github.com/sourcekris/ggClaim/internal/epic"
	"github.com/sourcekris/ggClaim/internal/gog"
	"github.com/sourcekris/ggClaim/internal/storage"
	"github.com/sourcekris/ggClaim/internal/store"
	"github.com/sourcekris/ggClaim/internal/tui"
)

// LocalBackend wires real local storage, DPAPI vault, system Chrome/Edge go-rod
// browser manager, and registered Epic Games & GOG.com providers to the TUI & CLI.
type LocalBackend struct {
	mu       sync.Mutex
	storeMgr *storage.Manager
	brMgr    *browser.Manager
	games    []store.Game
	sessions []store.SessionState
	logs     []store.LogEvent
	events   chan store.LogEvent
	daemon   tui.DaemonStatus

	onAction       func(store.ActionEvent)
	onClaim        func(store.ClaimResult)
	onStartTray    func() (tui.DaemonStatus, error)
	onStopTray     func() (tui.DaemonStatus, error)
	onTestToast    func() error
	onSetAutostart func(bool) error
}

// NewLocalBackend creates a LocalBackend backed by %LocalAppData%\ggClaim (or customDir)
// and registers the Epic Games and GOG.com storefront providers.
func NewLocalBackend(customDir string) (*LocalBackend, error) {
	mgr, err := storage.Open(customDir)
	if err != nil {
		return nil, err
	}
	cfg := mgr.Config()
	brMgr := browser.NewManager(mgr.BrowserProfileDir(), cfg.BrowserPath)

	store.Register(epic.NewProvider(brMgr, cfg.Region))
	store.Register(gog.NewProvider(brMgr))

	sessions := mgr.Sessions()
	if len(sessions) == 0 {
		sessions = []store.SessionState{
			{Store: store.StoreEpic, StoreName: "Epic Games"},
			{Store: store.StoreGOG, StoreName: "GOG.com"},
		}
	}

	return &LocalBackend{
		storeMgr: mgr,
		brMgr:    brMgr,
		sessions: sessions,
		events:   make(chan store.LogEvent, 256),
	}, nil
}

// Storage returns the underlying storage manager.
func (b *LocalBackend) Storage() *storage.Manager { return b.storeMgr }

// Browser returns the isolated Chrome/Edge browser manager.
func (b *LocalBackend) Browser() *browser.Manager { return b.brMgr }

// SetHooks registers callbacks fired by the tray daemon for Toast alerts.
func (b *LocalBackend) SetHooks(onClaim func(store.ClaimResult), onAction func(store.ActionEvent)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.onClaim = onClaim
	b.onAction = onAction
}

// SetPlatformHooks attaches OS-level tray daemon, autostart, and toast handlers
// for standalone TUI mode without creating package import cycles.
func (b *LocalBackend) SetPlatformHooks(
	startTray func() (tui.DaemonStatus, error),
	stopTray func() (tui.DaemonStatus, error),
	testToast func() error,
	setAutostart func(bool) error,
) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.onStartTray = startTray
	b.onStopTray = stopTray
	b.onTestToast = testToast
	b.onSetAutostart = setAutostart
}

// SetDaemonStatus updates the displayed daemon status (used by the daemon & IPC bridge).
func (b *LocalBackend) SetDaemonStatus(st tui.DaemonStatus) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.daemon = st
}

// EmitLog appends a live log event for both TUI F5 Live Log and daemon subscribers.
func (b *LocalBackend) EmitLog(st store.StoreID, lvl store.LogLevel, msg string) {
	ev := store.LogEvent{
		Timestamp: time.Now(),
		Store:     st,
		Level:     lvl,
		Message:   msg,
	}
	b.mu.Lock()
	b.logs = append(b.logs, ev)
	if len(b.logs) > 200 {
		b.logs = b.logs[len(b.logs)-200:]
	}
	b.mu.Unlock()
	select {
	case b.events <- ev:
	default:
	}
}

func (b *LocalBackend) Snapshot(_ context.Context) (tui.Snapshot, error) {
	b.mu.Lock()
	games := append([]store.Game(nil), b.games...)
	sessions := append([]store.SessionState(nil), b.sessions...)
	logs := append([]store.LogEvent(nil), b.logs...)
	daemon := b.daemon
	b.mu.Unlock()

	cfg := b.storeMgr.Config()
	creds := map[store.StoreID]tui.CredentialSummary{
		store.StoreEpic: b.credSummary(store.StoreEpic),
		store.StoreGOG:  b.credSummary(store.StoreGOG),
	}

	sched := configToTUI(cfg)
	sched.BrowserName = b.brMgr.Info().Name

	return tui.Snapshot{
		Games:       games,
		Sessions:    sessions,
		History:     b.storeMgr.History(),
		Creds:       creds,
		Schedule:    sched,
		Daemon:      daemon,
		Logs:        logs,
		Screenshots: b.storeMgr.ScreenshotsDir(),
	}, nil
}

func (b *LocalBackend) RefreshFreeGames(ctx context.Context) ([]store.Game, error) {
	cfg := b.storeMgr.Config()

	var (
		wg        sync.WaitGroup
		epicGames []store.Game
		gogGames  []store.Game
		epicErr   error
		gogErr    error
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		b.EmitLog(store.StoreEpic, store.LogInfo, "Fetching Epic Games freeGamesPromotions catalog...")
		epicGames, epicErr = epic.FetchCatalog(ctx, nil, cfg.Region)
		if epicErr != nil {
			b.EmitLog(store.StoreEpic, store.LogError, epicErr.Error())
		} else {
			b.EmitLog(store.StoreEpic, store.LogOK, fmt.Sprintf("Found %d Epic offer(s)", len(epicGames)))
		}
	}()
	go func() {
		defer wg.Done()
		b.EmitLog(store.StoreGOG, store.LogInfo, "Checking GOG.com homepage for active giveaway...")
		gogGames, gogErr = gog.FetchGiveaway(ctx, nil)
		if gogErr != nil {
			b.EmitLog(store.StoreGOG, store.LogError, gogErr.Error())
		} else if len(gogGames) == 0 {
			b.EmitLog(store.StoreGOG, store.LogInfo, "No active GOG giveaway right now")
		} else {
			b.EmitLog(store.StoreGOG, store.LogOK, fmt.Sprintf("Active GOG giveaway: %s", gogGames[0].Title))
		}
	}()
	wg.Wait()

	all := make([]store.Game, 0, len(epicGames)+len(gogGames))
	all = append(all, epicGames...)
	all = append(all, gogGames...)

	for i := range all {
		if all[i].Upcoming {
			continue
		}
		if st, ok := b.storeMgr.LookupStatus(all[i].Store, all[i].ID, all[i].Title); ok {
			if st == store.StatusClaimed || st == store.StatusInLibrary || st == store.StatusManual {
				all[i].Status = st
			}
		}
	}

	b.mu.Lock()
	b.games = all
	b.mu.Unlock()

	if epicErr != nil && gogErr != nil {
		return all, fmt.Errorf("epic: %v; gog: %v", epicErr, gogErr)
	}
	return all, nil
}

func (b *LocalBackend) CheckSessions(ctx context.Context) ([]store.SessionState, error) {
	var out []store.SessionState
	for _, p := range store.Providers() {
		st, err := p.CheckSession(ctx, b.claimOpts(p.ID(), false, false))
		if err != nil {
			st = store.SessionState{
				Store:     p.ID(),
				StoreName: p.Name(),
				Error:     err.Error(),
				CheckedAt: time.Now(),
			}
		}
		out = append(out, st)
	}
	b.mu.Lock()
	b.sessions = out
	b.mu.Unlock()
	_ = b.storeMgr.SaveSessions(out)
	return out, nil
}

func (b *LocalBackend) LoginStore(ctx context.Context, id store.StoreID) (store.SessionState, error) {
	p, ok := store.Lookup(string(id))
	if !ok {
		return store.SessionState{Store: id, StoreName: id.DisplayName()}, fmt.Errorf("unknown store %s", id)
	}
	st, err := p.Login(ctx, b.claimOpts(id, false, true))
	b.mu.Lock()
	updated := false
	for i := range b.sessions {
		if b.sessions[i].Store == id {
			b.sessions[i] = st
			updated = true
		}
	}
	if !updated {
		b.sessions = append(b.sessions, st)
	}
	if st.LoggedIn && b.daemon.PendingAction != nil && b.daemon.PendingAction.Store == id {
		b.daemon.PendingAction = nil
	}
	snapSess := append([]store.SessionState(nil), b.sessions...)
	b.mu.Unlock()
	_ = b.storeMgr.SaveSessions(snapSess)
	return st, err
}

func (b *LocalBackend) ClaimGame(ctx context.Context, g store.Game, dryRun, showBrowser bool) (store.ClaimResult, error) {
	p, ok := store.Lookup(string(g.Store))
	if !ok {
		return store.ClaimResult{Game: g, Status: store.StatusFailed}, fmt.Errorf("unknown store %s", g.Store)
	}
	res, err := p.ClaimGame(ctx, g, b.claimOpts(g.Store, dryRun, showBrowser))
	b.afterClaim(res, dryRun)
	return res, err
}

func (b *LocalBackend) ClaimAll(ctx context.Context, filter store.StoreID, dryRun, showBrowser bool) ([]store.ClaimResult, error) {
	var all []store.ClaimResult
	for _, p := range store.Providers() {
		if filter != store.StoreAll && filter != "" && p.ID() != filter {
			continue
		}
		results, err := p.ClaimAll(ctx, b.claimOpts(p.ID(), dryRun, showBrowser))
		if err != nil {
			b.EmitLog(p.ID(), store.LogError, err.Error())
			continue
		}
		for _, r := range results {
			b.afterClaim(r, dryRun)
			all = append(all, r)
		}
	}
	return all, nil
}

func (b *LocalBackend) afterClaim(r store.ClaimResult, dryRun bool) {
	if (!dryRun || r.Status == store.StatusInLibrary || r.Status == store.StatusClaimed) && r.Status != "" && r.Status != store.StatusSkipped {
		_ = b.storeMgr.RecordClaim(r)
	}
	b.mu.Lock()
	for i := range b.games {
		if b.games[i].Store == r.Game.Store && (b.games[i].ID == r.Game.ID || b.games[i].Title == r.Game.Title) {
			b.games[i].Status = r.Status
		}
	}
	if r.Status == store.StatusClaimed && b.daemon.PendingAction != nil && b.daemon.PendingAction.Store == r.Game.Store {
		b.daemon.PendingAction = nil
	}
	cb := b.onClaim
	b.mu.Unlock()
	if cb != nil {
		cb(r)
	}
}

func (b *LocalBackend) OpenURL(target string) error {
	if strings.Contains(strings.ToLower(target), "store.epicgames.com") && epic.LauncherInstalled() {
		return epic.OpenInLauncher(target)
	}
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", target).Start()
}

func (b *LocalBackend) OpenBrowserForAction(ctx context.Context, id store.StoreID, target string) error {
	if target == "" {
		if id == store.StoreEpic {
			target = epic.StoreFreeURL
		} else {
			target = gog.StoreHomeURL
		}
	}

	// For Epic Games Store offers, prefer deep-linking straight into the installed
	// Epic Games Launcher (already signed in, zero browser CAPTCHA) and watching
	// Epic's GraphQL library automatically.
	if id == store.StoreEpic && epic.LauncherInstalled() && !strings.Contains(strings.ToLower(target), "/login") {
		if p, ok := store.Lookup(string(store.StoreEpic)); ok {
			if ep, ok := p.(*epic.Provider); ok {
				game := store.Game{ID: filepath.Base(target), Store: store.StoreEpic, URL: target}
				b.mu.Lock()
				for _, g := range b.games {
					if g.Store == store.StoreEpic && (g.URL == target || (g.ID != "" && strings.Contains(target, g.ID))) {
						game = g
						break
					}
				}
				b.mu.Unlock()

				owned := ep.HandoffAndVerify(ctx, game, b.claimOpts(store.StoreEpic, false, false))
				b.mu.Lock()
				if b.daemon.PendingAction != nil && b.daemon.PendingAction.Store == store.StoreEpic {
					b.daemon.PendingAction = nil
				}
				for i := range b.sessions {
					if b.sessions[i].Store == store.StoreEpic {
						b.sessions[i].NeedsAction = false
					}
				}
				b.mu.Unlock()
				if owned {
					b.afterClaim(store.ClaimResult{
						Game:      game,
						Status:    store.StatusClaimed,
						Message:   "Claimed via Epic Games Launcher (verified in Epic library)",
						Timestamp: time.Now(),
					}, false)
				}
				return nil
			}
		}
	}

	b.EmitLog(id, store.LogInfo, "Opening clean zero-CDP browser for manual verification: "+target)
	err := b.brMgr.OpenVisibleURL(ctx, target)
	if err == nil {
		b.mu.Lock()
		if b.daemon.PendingAction != nil && b.daemon.PendingAction.Store == id {
			b.daemon.PendingAction = nil
		}
		for i := range b.sessions {
			if b.sessions[i].Store == id {
				b.sessions[i].NeedsAction = false
			}
		}
		b.mu.Unlock()
		// Re-check store ownership/library cleanly now that the user closed the browser.
		if id == store.StoreEpic {
			b.EmitLog(id, store.LogInfo, "Verifying Epic library after clean browser closed...")
			vCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			_, _ = b.ClaimAll(vCtx, store.StoreEpic, true, false)
		}
	}
	return err
}

func (b *LocalBackend) OpenScreenshotsDir() error {
	dir := b.storeMgr.ScreenshotsDir()
	_ = os.MkdirAll(dir, 0o755)
	return exec.Command("explorer.exe", filepath.Clean(dir)).Start()
}

func (b *LocalBackend) ExportHistory() (string, error) {
	return b.storeMgr.ExportHistory()
}

func (b *LocalBackend) SaveSchedule(cfg tui.ScheduleConfig) (tui.ScheduleConfig, error) {
	b.mu.Lock()
	setAuto := b.onSetAutostart
	b.mu.Unlock()
	if setAuto != nil {
		if err := setAuto(cfg.StartWithWindows); err != nil {
			return cfg, err
		}
	}
	sc := b.storeMgr.Config()
	sc.Enabled = cfg.Enabled
	sc.IntervalHours = cfg.IntervalHours
	sc.StartWithWindows = cfg.StartWithWindows
	sc.ToastNotifications = cfg.ToastNotifications
	sc.AutoOpenOnCaptcha = cfg.AutoOpenOnCaptcha
	sc.GOGUnsubscribe = cfg.GOGUnsubscribe
	sc.ClaimHeadless = cfg.ClaimHeadless
	sc.NotifyOnAlreadyOwned = cfg.NotifyOnAlreadyOwned
	saved, err := b.storeMgr.SaveConfig(sc)
	if err != nil {
		return cfg, err
	}
	out := configToTUI(saved)
	out.BrowserName = b.brMgr.Info().Name
	return out, nil
}

func (b *LocalBackend) SaveCredentials(id store.StoreID, creds store.Credentials) (tui.CredentialSummary, error) {
	if _, err := b.storeMgr.SaveCredentials(id, creds); err != nil {
		return tui.CredentialSummary{Store: id}, err
	}
	b.EmitLog(id, store.LogOK, "Updated Windows DPAPI credential vault")
	return b.credSummary(id), nil
}

func (b *LocalBackend) ClearCredentials(id store.StoreID) (tui.CredentialSummary, error) {
	if err := b.storeMgr.ClearCredentials(id); err != nil {
		return tui.CredentialSummary{Store: id}, err
	}
	b.EmitLog(id, store.LogInfo, "Cleared Windows DPAPI credentials")
	return b.credSummary(id), nil
}

func (b *LocalBackend) ToggleDaemonPause() (tui.DaemonStatus, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.daemon.Paused = !b.daemon.Paused
	return b.daemon, nil
}

func (b *LocalBackend) StartTrayDaemon() (tui.DaemonStatus, error) {
	b.mu.Lock()
	fn := b.onStartTray
	b.mu.Unlock()
	if fn == nil {
		return b.daemon, fmt.Errorf("tray daemon hook not configured")
	}
	st, err := fn()
	if err == nil {
		b.SetDaemonStatus(st)
	}
	return st, err
}

func (b *LocalBackend) StopTrayDaemon() (tui.DaemonStatus, error) {
	b.mu.Lock()
	fn := b.onStopTray
	b.mu.Unlock()
	if fn == nil {
		return b.daemon, fmt.Errorf("tray daemon hook not configured")
	}
	st, err := fn()
	if err == nil {
		b.SetDaemonStatus(st)
	}
	return st, err
}

func (b *LocalBackend) TestToast() error {
	b.mu.Lock()
	fn := b.onTestToast
	b.mu.Unlock()
	if fn == nil {
		return fmt.Errorf("toast hook not configured")
	}
	return fn()
}

func (b *LocalBackend) Events() <-chan store.LogEvent { return b.events }

func (b *LocalBackend) credSummary(id store.StoreID) tui.CredentialSummary {
	creds, err := b.storeMgr.LoadCredentials(id)
	if err != nil {
		return tui.CredentialSummary{Store: id}
	}
	return tui.CredentialSummary{
		Store:          id,
		EmailMasked:    storage.MaskEmail(creds.Email),
		HasEmail:       creds.Email != "",
		HasPassword:    creds.Password != "",
		HasOTP:         creds.OTPSecret != "",
		HasParentalPIN: creds.ParentalPIN != "",
	}
}

func (b *LocalBackend) claimOpts(id store.StoreID, dryRun, showBrowser bool) store.ClaimOptions {
	cfg := b.storeMgr.Config()
	creds, _ := b.storeMgr.LoadCredentials(id)
	return store.ClaimOptions{
		DryRun:                dryRun,
		ShowBrowser:           showBrowser,
		AutoOpenOnCaptcha:     cfg.AutoOpenOnCaptcha,
		UnsubscribeNewsletter: cfg.GOGUnsubscribe,
		Credentials:           creds,
		Timeout:               60 * time.Second,
		LoginTimeout:          180 * time.Second,
		ScreenshotsDir:        b.storeMgr.ScreenshotsDir(),
		OnProgress: func(ev store.LogEvent) {
			if ev.Store == "" {
				ev.Store = id
			}
			b.EmitLog(ev.Store, ev.Level, ev.Message)
		},
		OnActionNeeded: func(act store.ActionEvent) {
			b.mu.Lock()
			actCopy := act
			b.daemon.PendingAction = &actCopy
			for i := range b.sessions {
				if b.sessions[i].Store == act.Store {
					b.sessions[i].NeedsAction = true
					b.sessions[i].ActionKind = act.Kind
					b.sessions[i].ActionReason = act.Message
					b.sessions[i].ActionURL = act.URL
				}
			}
			cb := b.onAction
			b.mu.Unlock()
			if cb != nil {
				cb(act)
			}
		},
	}
}

func configToTUI(c storage.Config) tui.ScheduleConfig {
	return tui.ScheduleConfig{
		Enabled:              c.Enabled,
		IntervalHours:        c.IntervalHours,
		StartWithWindows:     c.StartWithWindows,
		ToastNotifications:   c.ToastNotifications,
		AutoOpenOnCaptcha:    c.AutoOpenOnCaptcha,
		GOGUnsubscribe:       c.GOGUnsubscribe,
		BrowserPath:          c.BrowserPath,
		ClaimHeadless:        c.ClaimHeadless,
		NotifyOnAlreadyOwned: c.NotifyOnAlreadyOwned,
	}
}
