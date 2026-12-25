package store

import (
	"context"
	"time"
)

// StoreID uniquely identifies a supported storefront.
type StoreID string

const (
	StoreAll  StoreID = "all"
	StoreEpic StoreID = "epic"
	StoreGOG  StoreID = "gog"
)

// DisplayName returns a user-facing label for a StoreID.
func (id StoreID) DisplayName() string {
	switch id {
	case StoreEpic:
		return "Epic Games"
	case StoreGOG:
		return "GOG.com"
	case StoreAll:
		return "All Stores"
	default:
		return string(id)
	}
}

// GameStatus describes the current claim state of a free game offer.
type GameStatus string

const (
	StatusAvailable     GameStatus = "available"
	StatusUpcoming      GameStatus = "upcoming"
	StatusClaimed       GameStatus = "claimed"
	StatusInLibrary     GameStatus = "existed"
	StatusManual        GameStatus = "manual"
	StatusFailed        GameStatus = "failed"
	StatusUnavailable   GameStatus = "unavailable-in-region"
	StatusNeedsBaseGame GameStatus = "requires-base-game"
	StatusSkipped       GameStatus = "skipped"
	StatusCaptchaNeeded GameStatus = "captcha-needed"
	StatusLoginRequired GameStatus = "login-required"
	StatusEnded         GameStatus = "ended"
)

// Game describes a free or upcoming promotional game on a storefront.
type Game struct {
	ID               string     `json:"id"`
	Store            StoreID    `json:"store"`
	Title            string     `json:"title"`
	URL              string     `json:"url"`
	Namespace        string     `json:"namespace,omitempty"`
	CatalogItemIDs   []string   `json:"catalog_item_ids,omitempty"`
	OriginalPrice    string     `json:"original_price,omitempty"`
	StartTime        time.Time  `json:"start_time,omitempty"`
	EndTime          time.Time  `json:"end_time,omitempty"`
	Status           GameStatus `json:"status"`
	Upcoming         bool       `json:"upcoming,omitempty"`
	IsBundle         bool       `json:"is_bundle,omitempty"`
	BundleIncludes   []string   `json:"bundle_includes,omitempty"`
	Note             string     `json:"note,omitempty"`
}

// SessionState reports the authentication status of a storefront account.
type SessionState struct {
	Store        StoreID   `json:"store"`
	StoreName    string    `json:"store_name"`
	LoggedIn     bool      `json:"logged_in"`
	Username     string    `json:"username,omitempty"`
	CheckedAt    time.Time `json:"checked_at,omitempty"`
	NeedsAction  bool      `json:"needs_action,omitempty"`
	ActionKind   string    `json:"action_kind,omitempty"` // "login", "captcha", "mfa"
	ActionReason string    `json:"action_reason,omitempty"`
	ActionURL    string    `json:"action_url,omitempty"`
	Error        string    `json:"error,omitempty"`
}

// Credentials holds optional user-supplied credentials decrypted from Windows DPAPI
// strictly in memory for unattended login assistance.
type Credentials struct {
	Email       string `json:"email,omitempty"`
	Password    string `json:"password,omitempty"`
	OTPSecret   string `json:"otp_secret,omitempty"`
	ParentalPIN string `json:"parental_pin,omitempty"`
}

// ClaimOptions controls how a storefront login or claim operation executes.
type ClaimOptions struct {
	DryRun                bool
	ShowBrowser           bool
	AutoOpenOnCaptcha     bool
	UnsubscribeNewsletter bool
	Credentials           Credentials
	Timeout               time.Duration
	LoginTimeout          time.Duration
	ScreenshotsDir        string
	OnProgress            func(LogEvent)
	OnActionNeeded        func(ActionEvent)
}

// ClaimResult summarizes the outcome of attempting to claim a single game.
type ClaimResult struct {
	Game           Game       `json:"game"`
	Account        string     `json:"account,omitempty"`
	Status         GameStatus `json:"status"`
	Message        string     `json:"message,omitempty"`
	ScreenshotPath string     `json:"screenshot_path,omitempty"`
	Timestamp      time.Time  `json:"timestamp"`
}

// ClaimRecord is the persisted history representation stored in history.json.
type ClaimRecord struct {
	ID             string     `json:"id"`
	Store          StoreID    `json:"store"`
	Account        string     `json:"account,omitempty"`
	Title          string     `json:"title"`
	URL            string     `json:"url"`
	Status         GameStatus `json:"status"`
	Message        string     `json:"message,omitempty"`
	ScreenshotPath string     `json:"screenshot_path,omitempty"`
	ClaimedAt      time.Time  `json:"claimed_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// LogLevel categorizes live activity events in F5 Live Log.
type LogLevel string

const (
	LogInfo  LogLevel = "INFO"
	LogOK    LogLevel = "OK"
	LogWarn  LogLevel = "WARN"
	LogError LogLevel = "ERR"
)

// LogEvent represents a single timestamped activity line.
type LogEvent struct {
	Timestamp time.Time `json:"timestamp"`
	Store     StoreID   `json:"store,omitempty"`
	Level     LogLevel  `json:"level"`
	Message   string    `json:"message"`
}

// ActionEvent signals that a human-in-the-loop interaction (login, 2FA, or CAPTCHA)
// is required in the visible browser window.
type ActionEvent struct {
	Store     StoreID   `json:"store"`
	Kind      string    `json:"kind"` // "login", "captcha", "mfa"
	GameTitle string    `json:"game_title,omitempty"`
	URL       string    `json:"url,omitempty"`
	Message   string    `json:"message"`
	Timestamp time.Time `json:"timestamp"`
}

// Provider is the pluggable storefront interface registered in internal/store.
type Provider interface {
	ID() StoreID
	Name() string
	Aliases() []string

	// FetchFreeGames performs fast read-only discovery of current and upcoming freebies.
	FetchFreeGames(ctx context.Context) ([]Game, error)

	// CheckSession verifies whether the persistent browser profile is signed in.
	CheckSession(ctx context.Context, opts ClaimOptions) (SessionState, error)

	// Login signs in interactively (or with optional credentials/TOTP) and persists session cookies.
	Login(ctx context.Context, opts ClaimOptions) (SessionState, error)

	// ClaimGame claims one specific free game.
	ClaimGame(ctx context.Context, game Game, opts ClaimOptions) (ClaimResult, error)

	// ClaimAll discovers and claims all currently available free games on the store.
	ClaimAll(ctx context.Context, opts ClaimOptions) ([]ClaimResult, error)
}
