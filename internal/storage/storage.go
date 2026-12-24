package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sourcekris/ggClaim/internal/store"
)

// Config holds persisted user preferences stored in %LocalAppData%\ggClaim\config.json.
type Config struct {
	Enabled              bool   `json:"enabled"`
	IntervalHours        int    `json:"interval_hours"`
	StartWithWindows     bool   `json:"start_with_windows"`
	ToastNotifications   bool   `json:"toast_notifications"`
	AutoOpenOnCaptcha    bool   `json:"auto_open_on_captcha"`
	GOGUnsubscribe       bool   `json:"gog_unsubscribe"`
	BrowserPath          string `json:"browser_path,omitempty"`
	ClaimHeadless        bool   `json:"claim_headless"`
	NotifyOnAlreadyOwned bool   `json:"notify_on_already_owned"`
	Region               string `json:"region,omitempty"` // optional Epic country code override
}

// DefaultConfig returns sensible Windows 11 defaults.
func DefaultConfig() Config {
	return Config{
		Enabled:            true,
		IntervalHours:      6,
		StartWithWindows:   false,
		ToastNotifications: true,
		AutoOpenOnCaptcha:  false,
		GOGUnsubscribe:     true,
		ClaimHeadless:      true,
	}
}

type historyFile struct {
	Version int                 `json:"version"`
	Records []store.ClaimRecord `json:"records"`
}

// Manager coordinates thread-safe local persistence under %LocalAppData%\ggClaim.
type Manager struct {
	mu       sync.Mutex
	rootDir  string
	cfg      Config
	history  []store.ClaimRecord
	sessions []store.SessionState
	vault    map[store.StoreID]string // store ID -> base64(DPAPI ciphertext)
}

// DefaultRootDir returns %LocalAppData%\ggClaim on Windows.
func DefaultRootDir() (string, error) {
	if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
		return filepath.Join(local, "ggClaim"), nil
	}
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user data dir: %w", err)
	}
	return filepath.Join(cfgDir, "ggClaim"), nil
}

// Open initializes a storage Manager rooted at dir (or DefaultRootDir if empty).
func Open(dir string) (*Manager, error) {
	if strings.TrimSpace(dir) == "" {
		var err error
		dir, err = DefaultRootDir()
		if err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir %s: %w", dir, err)
	}
	m := &Manager{
		rootDir: dir,
		cfg:     DefaultConfig(),
		vault:   make(map[store.StoreID]string),
	}
	if err := m.loadAll(); err != nil {
		return nil, err
	}
	return m, nil
}

// RootDir returns the root data directory.
func (m *Manager) RootDir() string { return m.rootDir }

// BrowserProfileDir returns the isolated persistent browser user-data directory.
func (m *Manager) BrowserProfileDir() string { return filepath.Join(m.rootDir, "browser") }

// ScreenshotsDir returns the diagnostic screenshots directory.
func (m *Manager) ScreenshotsDir() string { return filepath.Join(m.rootDir, "screenshots") }

// Config returns a copy of the current configuration.
func (m *Manager) Config() Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

// SaveConfig validates and persists config.json atomically.
func (m *Manager) SaveConfig(cfg Config) (Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cfg.IntervalHours <= 0 {
		cfg.IntervalHours = 6
	}
	if err := writeJSONAtomic(filepath.Join(m.rootDir, "config.json"), cfg); err != nil {
		return m.cfg, err
	}
	m.cfg = cfg
	return m.cfg, nil
}

// History returns a snapshot of all persisted claim records sorted newest-first.
func (m *Manager) History() []store.ClaimRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]store.ClaimRecord, len(m.history))
	copy(out, m.history)
	sort.SliceStable(out, func(i, j int) bool {
		ti, tj := out[i].UpdatedAt, out[j].UpdatedAt
		if ti.IsZero() {
			ti = out[i].ClaimedAt
		}
		if tj.IsZero() {
			tj = out[j].ClaimedAt
		}
		return ti.After(tj)
	})
	return out
}

// LookupStatus checks whether a game has a known status in history (e.g. claimed/existed).
func (m *Manager) LookupStatus(st store.StoreID, gameID, title string) (store.GameStatus, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	normTitle := strings.ToLower(strings.TrimSpace(title))
	for _, r := range m.history {
		if r.Store != st {
			continue
		}
		if (gameID != "" && r.ID == gameID) || (normTitle != "" && strings.ToLower(strings.TrimSpace(r.Title)) == normTitle) {
			return r.Status, true
		}
	}
	return "", false
}

// RecordClaim inserts or updates a claim result in history.json.
func (m *Manager) RecordClaim(res store.ClaimResult) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := res.Timestamp
	if now.IsZero() {
		now = time.Now()
	}

	idx := -1
	normTitle := strings.ToLower(strings.TrimSpace(res.Game.Title))
	for i, r := range m.history {
		if r.Store != res.Game.Store {
			continue
		}
		if (res.Game.ID != "" && r.ID == res.Game.ID) ||
			(normTitle != "" && strings.ToLower(strings.TrimSpace(r.Title)) == normTitle) {
			idx = i
			break
		}
	}

	if idx >= 0 {
		rec := m.history[idx]
		// Preserve an earlier claimed status if a subsequent run reports existed.
		if rec.Status == store.StatusClaimed && res.Status == store.StatusInLibrary {
			// keep StatusClaimed
		} else if rec.Status == store.StatusFailed && res.Status == store.StatusInLibrary {
			rec.Status = store.StatusManual
		} else if res.Status != "" {
			rec.Status = res.Status
		}
		if res.Account != "" {
			rec.Account = res.Account
		}
		if res.Game.Title != "" && (rec.Title == "" || rec.Title == rec.ID) {
			rec.Title = res.Game.Title
		}
		if res.Game.URL != "" {
			rec.URL = res.Game.URL
		}
		if res.Message != "" {
			rec.Message = res.Message
		}
		if res.ScreenshotPath != "" {
			rec.ScreenshotPath = res.ScreenshotPath
		}
		if res.Status == store.StatusClaimed {
			rec.ClaimedAt = now
		}
		rec.UpdatedAt = now
		m.history[idx] = rec
	} else {
		rec := store.ClaimRecord{
			ID:             res.Game.ID,
			Store:          res.Game.Store,
			Account:        res.Account,
			Title:          res.Game.Title,
			URL:            res.Game.URL,
			Status:         res.Status,
			Message:        res.Message,
			ScreenshotPath: res.ScreenshotPath,
			ClaimedAt:      now,
			UpdatedAt:      now,
		}
		m.history = append(m.history, rec)
	}

	return writeJSONAtomic(filepath.Join(m.rootDir, "history.json"), historyFile{
		Version: 1,
		Records: m.history,
	})
}

// ExportHistory writes a timestamped human-readable JSON export under exports/.
func (m *Manager) ExportHistory() (string, error) {
	recs := m.History()
	exportDir := filepath.Join(m.rootDir, "exports")
	if err := os.MkdirAll(exportDir, 0o755); err != nil {
		return "", err
	}
	name := fmt.Sprintf("ggclaim-history-%s.json", time.Now().Format("20060102-150405"))
	dest := filepath.Join(exportDir, name)
	if err := writeJSONAtomic(dest, historyFile{Version: 1, Records: recs}); err != nil {
		return "", err
	}
	return dest, nil
}

// Sessions returns the last cached session states from sessions.json.
func (m *Manager) Sessions() []store.SessionState {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]store.SessionState, len(m.sessions))
	copy(out, m.sessions)
	return out
}

// SaveSessions persists the latest verified session states to sessions.json.
func (m *Manager) SaveSessions(sessions []store.SessionState) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions = append([]store.SessionState(nil), sessions...)
	return writeJSONAtomic(filepath.Join(m.rootDir, "sessions.json"), m.sessions)
}

func (m *Manager) loadAll() error {
	if err := readJSONIfExists(filepath.Join(m.rootDir, "config.json"), &m.cfg); err != nil {
		return fmt.Errorf("load config.json: %w", err)
	}
	if m.cfg.IntervalHours <= 0 {
		m.cfg.IntervalHours = 6
	}

	var hf historyFile
	if err := readJSONIfExists(filepath.Join(m.rootDir, "history.json"), &hf); err != nil {
		return fmt.Errorf("load history.json: %w", err)
	}
	m.history = hf.Records

	var v map[store.StoreID]string
	if err := readJSONIfExists(filepath.Join(m.rootDir, "vault.json"), &v); err != nil {
		return fmt.Errorf("load vault.json: %w", err)
	}
	if v != nil {
		m.vault = v
	}

	var sess []store.SessionState
	if err := readJSONIfExists(filepath.Join(m.rootDir, "sessions.json"), &sess); err != nil {
		return fmt.Errorf("load sessions.json: %w", err)
	}
	m.sessions = sess
	return nil
}

func readJSONIfExists(path string, dst any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil
	}
	return json.Unmarshal(data, dst)
}

func writeJSONAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		// On Windows, os.Rename may fail if target is temporarily locked; replace directly.
		_ = os.Remove(path)
		if err2 := os.Rename(tmp, path); err2 != nil {
			_ = os.Remove(tmp)
			return err2
		}
	}
	return nil
}

// MaskEmail obscures an email address for safe TUI display (e.g. "so***@example.com").
func MaskEmail(email string) string {
	email = strings.TrimSpace(email)
	if email == "" {
		return ""
	}
	local, domain, ok := strings.Cut(email, "@")
	if !ok {
		if len(email) <= 2 {
			return "**"
		}
		return email[:2] + "***"
	}
	if len(local) <= 2 {
		return local[:1] + "***@" + domain
	}
	return local[:2] + "***@" + domain
}
