//go:generate go run github.com/akavel/rsrc@v0.10.2 -arch amd64 -ico ../../resources/ggclaim.ico -o resource_windows_amd64.syso

package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"sync"
	"time"

	"github.com/sourcekris/ggClaim/internal/app"
	"github.com/sourcekris/ggClaim/internal/daemon"
	"github.com/sourcekris/ggClaim/internal/store"
	"github.com/sourcekris/ggClaim/internal/tray"
	"github.com/sourcekris/ggClaim/internal/tui"
)

var version = "0.1.0"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return runTUI()
	}

	switch args[0] {
	case "tui":
		return runTUI()
	case "daemon", "tray":
		return runDaemon(args[1:])
	case "check", "list":
		return runCheck(args[1:])
	case "login":
		return runLogin(args[1:])
	case "claim":
		return runClaim(args[1:])
	case "status", "sessions":
		return runStatus()
	case "history":
		return runHistory(args[1:])
	case "version", "-v", "--version":
		fmt.Printf("ggClaim %s (Windows 11 • Epic Games + GOG.com)\n", version)
		return nil
	case "help", "-h", "--help":
		printUsage()
		return nil
	default:
		printUsage()
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func signalContext(timeout time.Duration) (context.Context, context.CancelFunc) {
	base, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	if timeout <= 0 {
		return base, stop
	}
	ctx, cancel := context.WithTimeout(base, timeout)
	return ctx, func() {
		cancel()
		stop()
	}
}

func runDaemon(args []string) error {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	detach := fs.Bool("detach", false, "spawn the system tray daemon in the background and exit")
	stopFlag := fs.Bool("stop", false, "stop the currently running system tray daemon")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if *stopFlag {
		client, ok := daemon.ProbeDaemon(daemon.DefaultPipeName)
		if !ok {
			fmt.Println("ggClaim System Tray daemon is not running.")
			return nil
		}
		defer client.Close()
		_, err := client.StopTrayDaemon()
		if err != nil {
			return err
		}
		fmt.Println("Stopped ggClaim System Tray daemon.")
		return nil
	}

	if *detach {
		st, err := daemon.SpawnDetachedDaemon()
		if err != nil {
			return err
		}
		fmt.Printf("Started ggClaim System Tray daemon in background (PID %d).\n", st.TrayPID)
		return nil
	}

	ctx, cancel := signalContext(0)
	defer cancel()
	return daemon.Run(ctx, version)
}

func runTUI() error {
	// Prefer attaching live to the running Windows 11 System Tray daemon via Named Pipe IPC.
	if ipcClient, ok := daemon.ProbeDaemon(daemon.DefaultPipeName); ok {
		defer ipcClient.Close()
		return tui.RunLoadingHost(ipcClient, version, func(emit func(tui.StartupUpdate), stop <-chan struct{}) {
			items := []tui.LoadingTaskItem{
				{Name: "Windows 11 Tray Daemon", Tag: "ipc", State: tui.TaskReady, Detail: "Attached via Named Pipe"},
				{Name: "Epic Games & GOG Catalogs", Tag: "stores", State: tui.TaskRunning, Detail: "Syncing live state..."},
			}
			emit(tui.StartupUpdate{
				Stage:   tui.StageTasks,
				Message: "Connecting to running ggClaim Tray daemon...",
				Items:   items,
			})

			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()

			snap, err := ipcClient.Snapshot(ctx)
			if err == nil && len(snap.Games) == 0 {
				if games, rerr := ipcClient.RefreshFreeGames(ctx); rerr == nil {
					snap.Games = games
				}
			}
			if err != nil {
				emit(tui.StartupUpdate{Stage: tui.StageTaskFailed, Index: 1, Detail: err.Error()})
			} else {
				emit(tui.StartupUpdate{Stage: tui.StageTaskReady, Index: 1, Detail: fmt.Sprintf("%d offer(s) synced", len(snap.Games))})
			}
			emit(tui.StartupUpdate{Stage: tui.StageDone, Snapshot: &snap, Err: err})
		})
	}

	// Standalone local mode (can launch tray daemon anytime with 'm' or F4 Schedule).
	backend, err := app.NewLocalBackend("")
	if err != nil {
		return fmt.Errorf("initialize local storage: %w", err)
	}
	backend.SetPlatformHooks(
		daemon.SpawnDetachedDaemon,
		func() (tui.DaemonStatus, error) {
			if c, ok := daemon.ProbeDaemon(daemon.DefaultPipeName); ok {
				defer c.Close()
				return c.StopTrayDaemon()
			}
			return tui.DaemonStatus{}, nil
		},
		func() error {
			return tray.ShowStandaloneToast("ggClaim — Test Notification", "Windows 11 Toast notifications are working!")
		},
		daemon.SetAutostart,
	)

	return tui.RunLoadingHost(backend, version, func(emit func(tui.StartupUpdate), stop <-chan struct{}) {
		cancelled := func() bool {
			select {
			case <-stop:
				return true
			default:
				return false
			}
		}

		brName := backend.Browser().Info().Name
		if brName == "" {
			brName = "Not found"
		}
		items := []tui.LoadingTaskItem{
			{Name: "Local History & DPAPI Vault", Tag: "storage", State: tui.TaskReady, Detail: backend.Storage().RootDir()},
			{Name: "System Browser (go-rod)", Tag: "browser", State: tui.TaskReady, Detail: brName},
			{Name: "Windows 11 Tray Daemon", Tag: "tray", State: tui.TaskReady, Detail: "Standalone (press m for tray)"},
			{Name: "Epic Games & GOG Catalogs", Tag: "stores", State: tui.TaskRunning, Detail: "Fetching live offers..."},
		}
		emit(tui.StartupUpdate{
			Stage:   tui.StageTasks,
			Message: "Loading storefronts and local state...",
			Items:   items,
		})

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			games, err := backend.RefreshFreeGames(ctx)
			if cancelled() {
				return
			}
			if err != nil {
				emit(tui.StartupUpdate{Stage: tui.StageTaskFailed, Index: 3, Detail: err.Error()})
			} else {
				avail := 0
				for _, g := range games {
					if !g.Upcoming && g.Status == store.StatusAvailable {
						avail++
					}
				}
				emit(tui.StartupUpdate{
					Stage:  tui.StageTaskReady,
					Index:  3,
					Detail: fmt.Sprintf("%d available, %d total", avail, len(games)),
				})
			}
		}()
		wg.Wait()
		if cancelled() {
			return
		}

		snap, err := backend.Snapshot(ctx)
		snap.Schedule.StartWithWindows = daemon.IsAutostartEnabled()
		emit(tui.StartupUpdate{
			Stage:    tui.StageDone,
			Snapshot: &snap,
			Err:      err,
		})
	})
}

func runCheck(args []string) error {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	storeFilter := fs.String("store", "all", "storefront filter: all, epic, or gog")
	if err := fs.Parse(args); err != nil {
		return err
	}

	backend, err := app.NewLocalBackend("")
	if err != nil {
		return err
	}
	ctx, cancel := signalContext(20 * time.Second)
	defer cancel()

	games, err := backend.RefreshFreeGames(ctx)
	if err != nil {
		return err
	}

	want := strings.ToLower(strings.TrimSpace(*storeFilter))
	shown := 0
	fmt.Printf("ggClaim %s — Free Games Check\n\n", version)
	for _, g := range games {
		if want != "" && want != "all" && string(g.Store) != want {
			continue
		}
		shown++
		kind := "FREE NOW"
		window := ""
		if g.Upcoming || g.Status == store.StatusUpcoming {
			kind = "UPCOMING"
			if !g.StartTime.IsZero() {
				window = "unlocks " + g.StartTime.Local().Format("2006-01-02 15:04")
			}
		} else {
			if g.Status != store.StatusAvailable {
				kind = formatCLIStatus(g.Status)
			}
			if !g.EndTime.IsZero() {
				window = "ends " + g.EndTime.Local().Format("2006-01-02 15:04")
			}
		}
		fmt.Printf("  [%-4s] %-10s  %-38s  %s\n", strings.ToUpper(string(g.Store)), kind, g.Title, window)
		if g.URL != "" {
			fmt.Printf("         %s\n", g.URL)
		}
	}
	if shown == 0 {
		fmt.Println("  No free games found for the selected storefront.")
	}
	return nil
}

func runLogin(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: ggclaim login <epic|gog>")
	}
	backend, err := app.NewLocalBackend("")
	if err != nil {
		return err
	}
	p, ok := store.Lookup(args[0])
	if !ok {
		return fmt.Errorf("unknown store %q (expected epic or gog)", args[0])
	}

	ctx, cancel := signalContext(5 * time.Minute)
	defer cancel()

	go printLiveLogs(ctx, backend.Events())
	st, err := backend.LoginStore(ctx, p.ID())
	if err != nil {
		return err
	}
	if st.LoggedIn {
		fmt.Printf("Signed in to %s as %s (session saved in %s)\n", st.StoreName, st.Username, backend.Browser().ProfileDir())
	} else {
		fmt.Printf("%s login not completed.\n", st.StoreName)
	}
	return nil
}

func runStatus() error {
	backend, err := app.NewLocalBackend("")
	if err != nil {
		return err
	}
	ctx, cancel := signalContext(90 * time.Second)
	defer cancel()

	fmt.Printf("ggClaim %s — Browser, Tray & Session Status\n", version)
	br := backend.Browser().Info()
	fmt.Printf("  Browser: %s (%s)\n", br.Name, br.Path)
	fmt.Printf("  Profile: %s\n", backend.Browser().ProfileDir())
	if client, ok := daemon.ProbeDaemon(daemon.DefaultPipeName); ok {
		snap, _ := client.Snapshot(ctx)
		client.Close()
		fmt.Printf("  Tray:    Running (PID %d, next run: %s)\n\n", snap.Daemon.TrayPID, snap.Daemon.NextRun.Format("15:04"))
	} else {
		fmt.Printf("  Tray:    Not running (start with `ggclaim daemon --detach`)\n\n")
	}

	sessions, err := backend.CheckSessions(ctx)
	if err != nil {
		return err
	}
	for _, s := range sessions {
		if s.LoggedIn {
			fmt.Printf("  [%-4s] SIGNED IN   %s\n", strings.ToUpper(string(s.Store)), s.Username)
		} else if s.Error != "" {
			fmt.Printf("  [%-4s] ERROR       %s\n", strings.ToUpper(string(s.Store)), s.Error)
		} else {
			fmt.Printf("  [%-4s] SIGNED OUT  (run `ggclaim login %s`)\n", strings.ToUpper(string(s.Store)), s.Store)
		}
	}
	return nil
}

func runClaim(args []string) error {
	fs := flag.NewFlagSet("claim", flag.ContinueOnError)
	storeFilter := fs.String("store", "all", "storefront: all, epic, or gog")
	dryRun := fs.Bool("dry-run", false, "run full flow without submitting final order")
	show := fs.Bool("show", false, "show browser window while claiming")
	if err := fs.Parse(args); err != nil {
		return err
	}

	backend, err := app.NewLocalBackend("")
	if err != nil {
		return err
	}

	filter := store.StoreAll
	if want := strings.ToLower(strings.TrimSpace(*storeFilter)); want != "" && want != "all" {
		p, ok := store.Lookup(want)
		if !ok {
			return fmt.Errorf("unknown store %q (expected all, epic, or gog)", want)
		}
		filter = p.ID()
	}

	ctx, cancel := signalContext(5 * time.Minute)
	defer cancel()

	go printLiveLogs(ctx, backend.Events())
	results, err := backend.ClaimAll(ctx, filter, *dryRun, *show)
	if err != nil {
		return err
	}
	fmt.Println()
	if len(results) == 0 {
		fmt.Println("No claimable offers processed.")
		return nil
	}
	for _, r := range results {
		fmt.Printf("  [%-4s] %-14s  %s — %s\n",
			strings.ToUpper(string(r.Game.Store)),
			formatCLIStatus(r.Status),
			r.Game.Title,
			r.Message,
		)
	}
	return nil
}

func runHistory(args []string) error {
	fs := flag.NewFlagSet("history", flag.ContinueOnError)
	exportFlag := fs.Bool("export", false, "export claim history to JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	backend, err := app.NewLocalBackend("")
	if err != nil {
		return err
	}
	if *exportFlag {
		dest, err := backend.ExportHistory()
		if err != nil {
			return err
		}
		fmt.Printf("Exported claim history to %s\n", dest)
		return nil
	}
	recs := backend.Storage().History()
	if len(recs) == 0 {
		fmt.Println("No claim history recorded yet.")
		return nil
	}
	fmt.Printf("Claim history (%d record(s)):\n\n", len(recs))
	for _, r := range recs {
		when := r.ClaimedAt
		if when.IsZero() {
			when = r.UpdatedAt
		}
		fmt.Printf("  %s  [%-4s]  %-10s  %s (%s)\n",
			when.Local().Format("2006-01-02 15:04"),
			strings.ToUpper(string(r.Store)),
			formatCLIStatus(r.Status),
			r.Title,
			r.Account,
		)
	}
	return nil
}

func formatCLIStatus(st store.GameStatus) string {
	switch st {
	case store.StatusClaimed, store.StatusManual:
		return "CLAIMED"
	case store.StatusInLibrary:
		return "OWNED"
	default:
		return strings.ToUpper(string(st))
	}
}

func printLiveLogs(ctx context.Context, ch <-chan store.LogEvent) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			fmt.Printf("%s [%s] [%s] %s\n",
				ev.Timestamp.Format("15:04:05"),
				ev.Level,
				strings.ToUpper(string(ev.Store)),
				ev.Message,
			)
		}
	}
}

func printUsage() {
	fmt.Printf(`ggClaim %s — Good Game Claim (Windows 11)
Pure-Go BubbleTea TUI, CLI & System Tray free-game claimer for Epic Games & GOG.com.

Usage:
  ggclaim                               Launch the interactive BubbleTea TUI (attaches to tray daemon if running)
  ggclaim tui                           Launch the interactive BubbleTea TUI
  ggclaim daemon [--detach | --stop]    Run or control the Windows 11 System Tray scheduler daemon
  ggclaim check [--store epic|gog]      Check live Epic Games & GOG freebies
  ggclaim status                        Verify browser, tray daemon & saved session sign-in state
  ggclaim login <epic|gog>              Sign in interactively via isolated Chrome/Edge
  ggclaim claim [--store ...] [--dry-run] [--show]
                                        Claim currently available free games
  ggclaim history [--export]            View or export local claim history
  ggclaim version                       Show version information
  ggclaim help                          Show this help message
`, version)
}
