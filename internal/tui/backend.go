package tui

import (
	"context"
	"time"

	"github.com/sourcekris/ggClaim/internal/store"
)

// ScheduleConfig holds user-editable scheduler & notification settings surfaced in F4 Schedule.
type ScheduleConfig struct {
	Enabled               bool   `json:"enabled"`
	IntervalHours         int    `json:"interval_hours"`
	StartWithWindows      bool   `json:"start_with_windows"`
	ToastNotifications    bool   `json:"toast_notifications"`
	AutoOpenOnCaptcha     bool   `json:"auto_open_on_captcha"`
	GOGUnsubscribe        bool   `json:"gog_unsubscribe"`
	BrowserPath           string `json:"browser_path,omitempty"`
	BrowserName           string `json:"browser_name,omitempty"`
	ClaimHeadless         bool   `json:"claim_headless"`
	NotifyOnAlreadyOwned  bool   `json:"notify_on_already_owned"`
}

// CredentialSummary reports non-secret presence metadata for saved DPAPI credentials.
type CredentialSummary struct {
	Store          store.StoreID
	EmailMasked    string
	HasEmail       bool
	HasPassword    bool
	HasOTP         bool
	HasParentalPIN bool
}

// DaemonStatus summarizes the live state of the Windows 11 System Tray daemon & scheduler.
type DaemonStatus struct {
	Connected       bool
	Running         bool
	Paused          bool
	NextRun         time.Time
	LastRun         time.Time
	LastRunSummary  string
	PendingAction   *store.ActionEvent
	TrayPID         int
}

// Snapshot carries an atomic view of current ggClaim state into the TUI.
type Snapshot struct {
	Games       []store.Game
	Sessions    []store.SessionState
	History     []store.ClaimRecord
	Creds       map[store.StoreID]CredentialSummary
	Schedule    ScheduleConfig
	Daemon      DaemonStatus
	Logs        []store.LogEvent
	Screenshots string
}

// Backend abstracts local/IPC operations so the BubbleTea TUI works identically
// in standalone mode, connected to the System Tray daemon, or in unit tests.
type Backend interface {
	Snapshot(ctx context.Context) (Snapshot, error)
	RefreshFreeGames(ctx context.Context) ([]store.Game, error)
	CheckSessions(ctx context.Context) ([]store.SessionState, error)
	LoginStore(ctx context.Context, id store.StoreID) (store.SessionState, error)
	ClaimGame(ctx context.Context, game store.Game, dryRun, showBrowser bool) (store.ClaimResult, error)
	ClaimAll(ctx context.Context, filter store.StoreID, dryRun, showBrowser bool) ([]store.ClaimResult, error)
	OpenURL(url string) error
	OpenBrowserForAction(ctx context.Context, id store.StoreID, url string) error
	OpenScreenshotsDir() error
	ExportHistory() (string, error)
	SaveSchedule(cfg ScheduleConfig) (ScheduleConfig, error)
	SaveCredentials(id store.StoreID, creds store.Credentials) (CredentialSummary, error)
	ClearCredentials(id store.StoreID) (CredentialSummary, error)
	ToggleDaemonPause() (DaemonStatus, error)
	StartTrayDaemon() (DaemonStatus, error)
	StopTrayDaemon() (DaemonStatus, error)
	TestToast() error
	Events() <-chan store.LogEvent
}
