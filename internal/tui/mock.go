package tui

import (
	"context"
	"sync"
	"time"

	"github.com/sourcekris/ggClaim/internal/store"
)

// MockBackend provides deterministic in-memory data for unit tests and Milestone 1 preview.
type MockBackend struct {
	mu       sync.Mutex
	snap     Snapshot
	events   chan store.LogEvent
	Toasted  int
	Opened   []string
	Exported int
}

// NewMockBackend creates a richly populated mock backend mirroring real Epic + GOG state.
func NewMockBackend() *MockBackend {
	now := time.Now()
	ch := make(chan store.LogEvent, 32)
	return &MockBackend{
		events: ch,
		snap: Snapshot{
			Games: []store.Game{
				{
					ID:            "fortune-seller",
					Store:         store.StoreEpic,
					Title:         "Fortune Seller",
					URL:           "https://store.epicgames.com/en-US/p/fortune-seller",
					OriginalPrice: "$19.99",
					EndTime:       now.Add(18 * time.Hour),
					Status:        store.StatusAvailable,
				},
				{
					ID:            "mystery-game-9",
					Store:         store.StoreEpic,
					Title:         "Mystery Game 9 - Holiday Sale",
					URL:           "https://store.epicgames.com/en-US/free-games",
					OriginalPrice: "Mystery",
					StartTime:     now.Add(18 * time.Hour),
					EndTime:       now.Add(42 * time.Hour),
					Status:        store.StatusUpcoming,
					Upcoming:      true,
				},
				{
					ID:            "gog-classic-bundle",
					Store:         store.StoreGOG,
					Title:         "GOG Winter Giveaway (Demo)",
					URL:           "https://www.gog.com/en",
					OriginalPrice: "$9.99",
					EndTime:       now.Add(52 * time.Hour),
					Status:        store.StatusAvailable,
				},
			},
			Sessions: []store.SessionState{
				{Store: store.StoreEpic, StoreName: "Epic Games", LoggedIn: true, Username: "sourcekris", CheckedAt: now.Add(-5 * time.Minute)},
				{Store: store.StoreGOG, StoreName: "GOG.com", LoggedIn: true, Username: "sourcekris", CheckedAt: now.Add(-5 * time.Minute)},
			},
			History: []store.ClaimRecord{
				{ID: "control", Store: store.StoreEpic, Account: "sourcekris", Title: "Control Ultimate Edition", URL: "https://store.epicgames.com/p/control", Status: store.StatusClaimed, ClaimedAt: now.AddDate(0, 0, -3)},
				{ID: "ghostrunner", Store: store.StoreGOG, Account: "sourcekris", Title: "Ghostrunner", URL: "https://www.gog.com/game/ghostrunner", Status: store.StatusClaimed, ClaimedAt: now.AddDate(0, 0, -10)},
			},
			Creds: map[store.StoreID]CredentialSummary{
				store.StoreEpic: {Store: store.StoreEpic, EmailMasked: "so***@example.com", HasEmail: true, HasPassword: true, HasOTP: true},
				store.StoreGOG:  {Store: store.StoreGOG},
			},
			Schedule: ScheduleConfig{
				Enabled:            true,
				IntervalHours:      6,
				StartWithWindows:   false,
				ToastNotifications: true,
				AutoOpenOnCaptcha:  false,
				GOGUnsubscribe:     true,
				BrowserName:        "Google Chrome",
				ClaimHeadless:      true,
			},
			Daemon: DaemonStatus{
				Connected:      true,
				Running:        true,
				Paused:         false,
				NextRun:        now.Add(4*time.Hour + 15*time.Minute),
				LastRun:        now.Add(-1*time.Hour - 45*time.Minute),
				LastRunSummary: "0 new, 1 owned",
			},
			Logs: []store.LogEvent{
				{Timestamp: now.Add(-2 * time.Minute), Store: store.StoreEpic, Level: store.LogOK, Message: "Catalog fetched: 1 active, 1 upcoming"},
				{Timestamp: now.Add(-2 * time.Minute), Store: store.StoreGOG, Level: store.LogInfo, Message: "Checked gog.com giveaway banner"},
			},
		},
	}
}

func (m *MockBackend) Snapshot(context.Context) (Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snap, nil
}

func (m *MockBackend) RefreshFreeGames(context.Context) ([]store.Game, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]store.Game(nil), m.snap.Games...), nil
}

func (m *MockBackend) CheckSessions(context.Context) ([]store.SessionState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]store.SessionState(nil), m.snap.Sessions...), nil
}

func (m *MockBackend) LoginStore(_ context.Context, id store.StoreID) (store.SessionState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := store.SessionState{
		Store:     id,
		StoreName: id.DisplayName(),
		LoggedIn:  true,
		Username:  "sourcekris",
		CheckedAt: time.Now(),
	}
	return st, nil
}

func (m *MockBackend) ClaimGame(_ context.Context, g store.Game, dryRun, _ bool) (store.ClaimResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	status := store.StatusClaimed
	msg := "Claimed successfully"
	if dryRun {
		status = store.StatusSkipped
		msg = "Dry-run skipped order submission"
	}
	for i := range m.snap.Games {
		if m.snap.Games[i].ID == g.ID {
			m.snap.Games[i].Status = status
		}
	}
	return store.ClaimResult{Game: g, Account: "sourcekris", Status: status, Message: msg, Timestamp: time.Now()}, nil
}

func (m *MockBackend) ClaimAll(ctx context.Context, filter store.StoreID, dryRun, show bool) ([]store.ClaimResult, error) {
	m.mu.Lock()
	games := append([]store.Game(nil), m.snap.Games...)
	m.mu.Unlock()
	var results []store.ClaimResult
	for _, g := range games {
		if g.Upcoming || (filter != store.StoreAll && filter != "" && g.Store != filter) {
			continue
		}
		res, _ := m.ClaimGame(ctx, g, dryRun, show)
		results = append(results, res)
	}
	return results, nil
}

func (m *MockBackend) OpenURL(u string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Opened = append(m.Opened, u)
	return nil
}

func (m *MockBackend) OpenBrowserForAction(_ context.Context, _ store.StoreID, u string) error {
	return m.OpenURL(u)
}

func (m *MockBackend) OpenScreenshotsDir() error { return nil }

func (m *MockBackend) ExportHistory() (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Exported++
	return `history-export.json`, nil
}

func (m *MockBackend) SaveSchedule(cfg ScheduleConfig) (ScheduleConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.snap.Schedule = cfg
	return cfg, nil
}

func (m *MockBackend) SaveCredentials(id store.StoreID, creds store.Credentials) (CredentialSummary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sum := CredentialSummary{
		Store:          id,
		HasEmail:       creds.Email != "",
		EmailMasked:    "saved***",
		HasPassword:    creds.Password != "",
		HasOTP:         creds.OTPSecret != "",
		HasParentalPIN: creds.ParentalPIN != "",
	}
	if m.snap.Creds == nil {
		m.snap.Creds = make(map[store.StoreID]CredentialSummary)
	}
	m.snap.Creds[id] = sum
	return sum, nil
}

func (m *MockBackend) ClearCredentials(id store.StoreID) (CredentialSummary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sum := CredentialSummary{Store: id}
	m.snap.Creds[id] = sum
	return sum, nil
}

func (m *MockBackend) ToggleDaemonPause() (DaemonStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.snap.Daemon.Paused = !m.snap.Daemon.Paused
	return m.snap.Daemon, nil
}

func (m *MockBackend) StartTrayDaemon() (DaemonStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.snap.Daemon.Running = true
	m.snap.Daemon.Connected = true
	return m.snap.Daemon, nil
}

func (m *MockBackend) StopTrayDaemon() (DaemonStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.snap.Daemon.Running = false
	m.snap.Daemon.Connected = false
	return m.snap.Daemon, nil
}

func (m *MockBackend) TestToast() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Toasted++
	return nil
}

func (m *MockBackend) Events() <-chan store.LogEvent {
	return m.events
}
