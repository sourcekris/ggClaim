//go:build windows

package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/windows"

	"github.com/sourcekris/ggClaim/internal/app"
	"github.com/sourcekris/ggClaim/internal/storage"
	"github.com/sourcekris/ggClaim/internal/store"
	"github.com/sourcekris/ggClaim/internal/tray"
	"github.com/sourcekris/ggClaim/internal/tui"
)

const daemonMutexName = `Local\ggClaim-DaemonInstance`

// Daemon runs the Windows 11 System Tray icon, built-in periodic claim scheduler,
// Windows 11 Toast notifications, and local Named Pipe IPC server.
type Daemon struct {
	backend *app.LocalBackend
	tray    *tray.Controller
	ipc     *PipeServer
	version string

	mu             sync.Mutex
	paused         bool
	nextRun        time.Time
	lastRun        time.Time
	lastRunSummary string
	pendingAction  *store.ActionEvent
	runningCheck   bool

	ctx    context.Context
	cancel context.CancelFunc
}

// Run starts the single-instance Windows 11 System Tray daemon and blocks until
// Quit is selected from the tray menu, Stop IPC is invoked, or ctx is cancelled.
func Run(ctx context.Context, version string) error {
	// Enforce single running tray daemon instance via Windows named mutex.
	namePtr, err := windows.UTF16PtrFromString(daemonMutexName)
	if err != nil {
		return err
	}
	hMutex, err := windows.CreateMutex(nil, true, namePtr)
	if hMutex == 0 {
		return fmt.Errorf("CreateMutex(%s): %w", daemonMutexName, err)
	}
	if err == windows.ERROR_ALREADY_EXISTS {
		_ = windows.CloseHandle(hMutex)
		return fmt.Errorf("ggClaim System Tray daemon is already running")
	}
	defer func() {
		_ = windows.ReleaseMutex(hMutex)
		_ = windows.CloseHandle(hMutex)
	}()

	backend, err := app.NewLocalBackend("")
	if err != nil {
		return err
	}

	dCtx, cancel := context.WithCancel(ctx)
	d := &Daemon{
		backend: backend,
		version: version,
		ctx:     dCtx,
		cancel:  cancel,
	}

	cfg := backend.Storage().Config()
	d.nextRun = computeNextRun(cfg)
	d.syncStatus()

	backend.SetHooks(d.onClaimed, d.onActionNeeded)

	// Start Windows 11 System Tray icon & menu.
	tr, err := tray.Start(d.trayState(), tray.Handlers{
		OnOpenTUI: func() {
			_ = OpenTUITerminal()
		},
		OnCheckNow: func() {
			go d.runScheduledCycle(true)
		},
		OnResolveAction: func() {
			go d.resolvePendingAction()
		},
		OnTogglePause: func() {
			d.togglePause()
		},
		OnToggleAutostart: func() {
			d.toggleAutostart()
		},
		OnToastClick: func() {
			d.mu.Lock()
			hasPending := d.pendingAction != nil
			d.mu.Unlock()
			if hasPending {
				go d.resolvePendingAction()
			} else {
				_ = OpenTUITerminal()
			}
		},
		OnQuit: func() {
			cancel()
		},
	})
	if err != nil {
		cancel()
		return fmt.Errorf("start Windows 11 system tray: %w", err)
	}
	d.tray = tr
	defer tr.Stop()

	// Start local Named Pipe IPC server.
	d.ipc = NewPipeServer(DefaultPipeName, d.handleRPC)
	if err := d.ipc.Start(dCtx); err != nil {
		cancel()
		return fmt.Errorf("start named pipe IPC: %w", err)
	}
	defer d.ipc.Close()

	backend.EmitLog("", store.LogOK, fmt.Sprintf("ggClaim %s System Tray daemon started (PID %d)", version, os.Getpid()))

	// Start built-in scheduler loop (handles sleep/wake catch-up cleanly).
	go d.schedulerLoop()

	<-dCtx.Done()
	backend.EmitLog("", store.LogInfo, "Shutting down ggClaim System Tray daemon...")
	return nil
}

func (d *Daemon) schedulerLoop() {
	// Run a quick lightweight catalog check 10 seconds after daemon boot if enabled.
	bootTimer := time.NewTimer(10 * time.Second)
	defer bootTimer.Stop()

	// Poll every 30s against wall clock so Modern Standby sleep/wake catches missed runs immediately.
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-d.ctx.Done():
			return
		case <-bootTimer.C:
			cfg := d.backend.Storage().Config()
			d.mu.Lock()
			paused := d.paused
			d.mu.Unlock()
			if cfg.Enabled && !paused {
				d.runScheduledCycle(false)
			}
		case <-ticker.C:
			cfg := d.backend.Storage().Config()
			d.mu.Lock()
			paused := d.paused
			due := !d.nextRun.IsZero() && time.Now().After(d.nextRun)
			d.mu.Unlock()
			if cfg.Enabled && !paused && due {
				d.runScheduledCycle(false)
			}
		}
	}
}

func (d *Daemon) runScheduledCycle(manual bool) {
	d.mu.Lock()
	if d.runningCheck {
		d.mu.Unlock()
		return
	}
	d.runningCheck = true
	d.mu.Unlock()

	defer func() {
		cfg := d.backend.Storage().Config()
		d.mu.Lock()
		d.runningCheck = false
		d.lastRun = time.Now()
		d.nextRun = computeNextRun(cfg)
		d.mu.Unlock()
		d.syncStatus()
	}()

	d.backend.EmitLog("", store.LogInfo, "Running free-game discovery check...")
	ctx, cancel := context.WithTimeout(d.ctx, 5*time.Minute)
	defer cancel()

	games, err := d.backend.RefreshFreeGames(ctx)
	if err != nil {
		d.setRunSummary("check error")
		d.backend.EmitLog("", store.LogError, "Catalog refresh failed: "+err.Error())
		return
	}

	// Only launch Chrome/Edge for stores that actually have unclaimed active offers (or if manual).
	needEpic := manual
	needGOG := manual
	for _, g := range games {
		if g.Upcoming || g.Status == store.StatusUpcoming {
			continue
		}
		if g.Status == store.StatusClaimed || g.Status == store.StatusInLibrary || g.Status == store.StatusManual {
			continue
		}
		if g.Store == store.StoreEpic {
			needEpic = true
		} else if g.Store == store.StoreGOG {
			needGOG = true
		}
	}

	if !needEpic && !needGOG {
		d.setRunSummary("all current freebies already owned")
		d.backend.EmitLog("", store.LogOK, "All current free games are already claimed/owned — browser launch skipped")
		return
	}

	cfg := d.backend.Storage().Config()
	showBrowser := !cfg.ClaimHeadless

	claimed, owned, attention := 0, 0, 0
	runStore := func(id store.StoreID) {
		results, err := d.backend.ClaimAll(ctx, id, false, showBrowser)
		if err != nil {
			attention++
			d.backend.EmitLog(id, store.LogError, err.Error())
			return
		}
		for _, r := range results {
			switch r.Status {
			case store.StatusClaimed:
				claimed++
			case store.StatusInLibrary, store.StatusManual:
				owned++
			case store.StatusCaptchaNeeded, store.StatusLoginRequired, store.StatusFailed:
				attention++
			}
		}
	}

	if needEpic {
		runStore(store.StoreEpic)
	}
	if needGOG {
		runStore(store.StoreGOG)
	}

	summary := fmt.Sprintf("%d claimed, %d owned", claimed, owned)
	if attention > 0 {
		summary += fmt.Sprintf(", %d need attention", attention)
	}
	d.setRunSummary(summary)
	d.backend.EmitLog("", store.LogOK, "Scheduled cycle finished: "+summary)
}

func (d *Daemon) setRunSummary(s string) {
	d.mu.Lock()
	d.lastRunSummary = s
	d.mu.Unlock()
}

func (d *Daemon) onClaimed(r store.ClaimResult) {
	cfg := d.backend.Storage().Config()
	if !cfg.ToastNotifications || d.tray == nil {
		return
	}
	if r.Status == store.StatusClaimed {
		d.tray.Notify(
			"ggClaim — Free Game Claimed!",
			fmt.Sprintf("%s (%s) was added to your library.", r.Game.Title, r.Game.Store.DisplayName()),
			false,
		)
	} else if r.Status == store.StatusInLibrary && cfg.NotifyOnAlreadyOwned {
		d.tray.Notify(
			"ggClaim — Already Owned",
			fmt.Sprintf("%s (%s) is already in your library.", r.Game.Title, r.Game.Store.DisplayName()),
			false,
		)
	}
}

func (d *Daemon) onActionNeeded(act store.ActionEvent) {
	d.mu.Lock()
	actCopy := act
	d.pendingAction = &actCopy
	d.mu.Unlock()
	d.syncStatus()

	cfg := d.backend.Storage().Config()
	if cfg.ToastNotifications && d.tray != nil {
		title := fmt.Sprintf("ggClaim — %s Action Needed", act.Store.DisplayName())
		body := act.Message + " Click this notification or use the tray icon to open the browser."
		d.tray.Notify(title, body, true)
	}
	if cfg.AutoOpenOnCaptcha {
		go d.resolvePendingAction()
	}
}

func (d *Daemon) resolvePendingAction() {
	d.mu.Lock()
	act := d.pendingAction
	d.mu.Unlock()
	if act == nil {
		return
	}
	ctx, cancel := context.WithTimeout(d.ctx, 5*time.Minute)
	defer cancel()
	_ = d.backend.OpenBrowserForAction(ctx, act.Store, act.URL)
	d.mu.Lock()
	if d.pendingAction != nil && d.pendingAction.Store == act.Store {
		d.pendingAction = nil
	}
	d.mu.Unlock()
	d.syncStatus()
}

func (d *Daemon) togglePause() tui.DaemonStatus {
	d.mu.Lock()
	d.paused = !d.paused
	paused := d.paused
	d.mu.Unlock()
	if paused {
		d.backend.EmitLog("", store.LogWarn, "Background scheduler paused")
	} else {
		d.backend.EmitLog("", store.LogOK, "Background scheduler resumed")
	}
	d.syncStatus()
	return d.daemonStatus()
}

func (d *Daemon) toggleAutostart() {
	cfg := d.backend.Storage().Config()
	next := !cfg.StartWithWindows
	if err := SetAutostart(next); err != nil {
		d.backend.EmitLog("", store.LogError, "Autostart update failed: "+err.Error())
		return
	}
	cfg.StartWithWindows = next
	_, _ = d.backend.Storage().SaveConfig(cfg)
	d.syncStatus()
}

func (d *Daemon) daemonStatus() tui.DaemonStatus {
	d.mu.Lock()
	defer d.mu.Unlock()
	var pa *store.ActionEvent
	if d.pendingAction != nil {
		cp := *d.pendingAction
		pa = &cp
	}
	return tui.DaemonStatus{
		Connected:      true,
		Running:        true,
		Paused:         d.paused,
		NextRun:        d.nextRun,
		LastRun:        d.lastRun,
		LastRunSummary: d.lastRunSummary,
		PendingAction:  pa,
		TrayPID:        os.Getpid(),
	}
}

func (d *Daemon) trayState() tray.State {
	d.mu.Lock()
	paused := d.paused
	nextRun := d.nextRun
	pa := d.pendingAction
	d.mu.Unlock()

	tip := "ggClaim — Epic Games & GOG"
	pendingText := ""
	if pa != nil {
		pendingText = pa.Message
		tip = fmt.Sprintf("ggClaim — Action needed (%s)", pa.Store.DisplayName())
	} else if paused {
		tip = "ggClaim — Scheduler Paused"
	} else if !nextRun.IsZero() {
		tip = fmt.Sprintf("ggClaim — Next check at %s", nextRun.Format("15:04"))
	}

	return tray.State{
		Tooltip:       tip,
		Paused:        paused,
		Autostart:     IsAutostartEnabled(),
		PendingAction: pendingText,
	}
}

func (d *Daemon) syncStatus() {
	st := d.daemonStatus()
	d.backend.SetDaemonStatus(st)
	if d.tray != nil {
		d.tray.UpdateState(d.trayState())
	}
}

func (d *Daemon) handleRPC(ctx context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case "ping":
		return map[string]any{"pid": os.Getpid(), "version": d.version}, nil

	case "snapshot":
		d.syncStatus()
		return d.backend.Snapshot(ctx)

	case "refresh":
		return d.backend.RefreshFreeGames(ctx)

	case "check_sessions":
		return d.backend.CheckSessions(ctx)

	case "login":
		var p storeIDParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return d.backend.LoginStore(ctx, p.Store)

	case "claim_game":
		var p claimGameParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return d.backend.ClaimGame(ctx, p.Game, p.DryRun, p.ShowBrowser)

	case "claim_all":
		var p claimAllParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return d.backend.ClaimAll(ctx, p.Filter, p.DryRun, p.ShowBrowser)

	case "open_action_browser":
		var p storeIDParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		go func() {
			bCtx, cancel := context.WithTimeout(d.ctx, 5*time.Minute)
			defer cancel()
			_ = d.backend.OpenBrowserForAction(bCtx, p.Store, p.URL)
			d.mu.Lock()
			if d.pendingAction != nil && d.pendingAction.Store == p.Store {
				d.pendingAction = nil
			}
			d.mu.Unlock()
			d.syncStatus()
		}()
		return nil, nil

	case "open_screenshots":
		return nil, d.backend.OpenScreenshotsDir()

	case "export_history":
		return d.backend.ExportHistory()

	case "save_schedule":
		var cfg tui.ScheduleConfig
		if err := json.Unmarshal(params, &cfg); err != nil {
			return nil, err
		}
		if err := SetAutostart(cfg.StartWithWindows); err != nil {
			return nil, err
		}
		saved, err := d.backend.SaveSchedule(cfg)
		if err != nil {
			return nil, err
		}
		d.mu.Lock()
		d.nextRun = computeNextRun(d.backend.Storage().Config())
		d.mu.Unlock()
		d.syncStatus()
		return saved, nil

	case "save_creds":
		var p saveCredsParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return d.backend.SaveCredentials(p.Store, p.Creds)

	case "clear_creds":
		var p storeIDParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return d.backend.ClearCredentials(p.Store)

	case "toggle_pause":
		return d.togglePause(), nil

	case "test_toast":
		if d.tray != nil {
			d.tray.Notify("ggClaim — Test Notification", "Windows 11 Toast alerts are active for claimed games & captchas.", false)
			return nil, nil
		}
		return nil, tray.ShowStandaloneToast("ggClaim — Test Notification", "Windows 11 Toast alerts are active.")

	case "stop":
		go func() {
			time.Sleep(100 * time.Millisecond)
			d.cancel()
		}()
		return nil, nil

	default:
		return nil, fmt.Errorf("unknown daemon RPC method %q", method)
	}
}

func computeNextRun(cfg storage.Config) time.Time {
	if !cfg.Enabled {
		return time.Time{}
	}
	hrs := cfg.IntervalHours
	if hrs <= 0 {
		hrs = 6
	}
	return time.Now().Add(time.Duration(hrs) * time.Hour)
}
