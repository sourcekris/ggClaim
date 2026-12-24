package browser

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
)

const (
	DefaultViewportWidth  = 1440
	DefaultViewportHeight = 960
)

var reUnsafeFilename = regexp.MustCompile(`[^a-zA-Z0-9 _\-.]`)

// LaunchOptions configures a single isolated Chrome/Edge browser session.
type LaunchOptions struct {
	Headless bool
	Width    int
	Height   int
}

// Manager coordinates exclusive access to ggClaim's isolated persistent
// Chrome/Edge user-data profile.
type Manager struct {
	mu           sync.Mutex
	profileDir   string
	overridePath string
	info         Info
}

// NewManager creates a browser Manager rooted at profileDir.
func NewManager(profileDir, overrideBrowserPath string) *Manager {
	info, _ := Detect(overrideBrowserPath)
	return &Manager{
		profileDir:   profileDir,
		overridePath: overrideBrowserPath,
		info:         info,
	}
}

// Info returns the detected browser name and executable path.
func (m *Manager) Info() Info {
	if m.info.Path == "" {
		info, _ := Detect(m.overridePath)
		m.info = info
	}
	return m.info
}

// ProfileDir returns the persistent user-data-dir path.
func (m *Manager) ProfileDir() string { return m.profileDir }

// Session wraps a live go-rod browser instance and its exclusive profile lock.
// Always call Close() to flush cookies cleanly and release the lock.
type Session struct {
	Browser  *rod.Browser
	Info     Info
	Headless bool
	width    int
	height   int

	launcher *launcher.Launcher
	inProcMu *sync.Mutex
	osLock   *osLock
	closed   bool
	closeMu  sync.Mutex
}

// Open acquires exclusive profile ownership and launches system Chrome/Edge
// against ggClaim's isolated persistent profile using minimal native user-mode
// flags (avoiding launcher.New()'s synthetic automation flags and outdated JS shims
// that break modern hCaptcha verification).
func (m *Manager) Open(ctx context.Context, opts LaunchOptions) (*Session, error) {
	info, err := Detect(m.overridePath)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(m.profileDir, 0o700); err != nil {
		return nil, fmt.Errorf("create browser profile dir: %w", err)
	}

	w := opts.Width
	if w < 1280 {
		w = DefaultViewportWidth
	}
	h := opts.Height
	if h < 800 {
		h = DefaultViewportHeight
	}

	// Acquire cross-process OS mutex first, then in-process mutex.
	osLck, err := acquireOSProfileLock(ctx)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()

	// Start from NewUserMode() instead of New() so Chrome runs with normal
	// site-isolation, normal networking, and zero synthetic automation switches.
	l := launcher.NewUserMode().
		Bin(info.Path).
		Set("remote-debugging-port", "0").
		UserDataDir(m.profileDir).
		Leakless(false). // Avoid Windows Defender false positives from embedded leakless helper.
		Set("lang", "en-US").
		Set("window-size", fmt.Sprintf("%d,%d", w, h)).
		Set("hide-crash-restore-bubble").
		Set("disable-blink-features", "AutomationControlled").
		Set("no-first-run").
		Set("no-default-browser-check")

	if opts.Headless {
		l = l.HeadlessNew(true)
	} else {
		l = l.Headless(false)
	}

	controlURL, err := l.Launch()
	if err != nil {
		m.mu.Unlock()
		osLck.release()
		return nil, fmt.Errorf("launch %s: %w", info.Name, err)
	}

	br := rod.New().ControlURL(controlURL)
	if err := br.Connect(); err != nil {
		l.Kill()
		m.mu.Unlock()
		osLck.release()
		return nil, fmt.Errorf("connect CDP to %s: %w", info.Name, err)
	}

	return &Session{
		Browser:  br,
		Info:     info,
		Headless: opts.Headless,
		width:    w,
		height:   h,
		launcher: l,
		inProcMu: &m.mu,
		osLock:   osLck,
	}, nil
}

// NewPage creates a clean page with a desktop viewport (>= 1280px wide so GOG's
// navbar and Epic's checkout UI never collapse). Does not inject legacy JS
// stealth shims that corrupt modern Chrome fingerprints.
func (s *Session) NewPage(ctx context.Context) (*rod.Page, error) {
	page, err := s.Browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
	if err != nil {
		return nil, fmt.Errorf("create page: %w", err)
	}
	page = page.Context(ctx)
	if s.Headless {
		_ = page.SetViewport(&proto.EmulationSetDeviceMetricsOverride{
			Width:             s.width,
			Height:            s.height,
			DeviceScaleFactor: 1,
			Mobile:            false,
		})
	}
	return page, nil
}

// SetCookies injects cookies into the browser context before navigating.
func (s *Session) SetCookies(cookies []*proto.NetworkCookieParam) error {
	return s.Browser.SetCookies(cookies)
}

// Close gracefully closes the browser so persistent session cookies flush cleanly,
// then releases both in-process and cross-process locks. Never deletes UserDataDir.
func (s *Session) Close() error {
	if s == nil {
		return nil
	}
	s.closeMu.Lock()
	if s.closed {
		s.closeMu.Unlock()
		return nil
	}
	s.closed = true
	s.closeMu.Unlock()

	var err error
	if s.Browser != nil {
		err = s.Browser.Close()
		// Brief grace window so Chrome/Edge flushes profile SQLite & lockfiles on Windows.
		time.Sleep(350 * time.Millisecond)
	}
	if s.launcher != nil {
		s.launcher.Kill()
	}
	if s.inProcMu != nil {
		s.inProcMu.Unlock()
	}
	if s.osLock != nil {
		s.osLock.release()
	}
	return err
}

// OpenNativeBrowser launches completely plain, unmodified system Chrome/Edge
// against ggClaim's isolated persistent profile with ZERO CDP debugging port,
// ZERO automation flags, and ZERO JS injection. Use this for interactive human
// login and manual CAPTCHA completion so hCaptcha/reCAPTCHA evaluates a genuine
// browser session without rejecting valid responses.
func (m *Manager) OpenNativeBrowser(ctx context.Context, targetURL string) error {
	info, err := Detect(m.overridePath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(m.profileDir, 0o700); err != nil {
		return fmt.Errorf("create browser profile dir: %w", err)
	}

	osLck, err := acquireOSProfileLock(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer func() {
		// Brief pause so Chrome/Edge finishes flushing cookie DB on window close.
		time.Sleep(400 * time.Millisecond)
		m.mu.Unlock()
		osLck.release()
	}()

	args := []string{
		"--user-data-dir=" + m.profileDir,
		"--no-first-run",
		"--no-default-browser-check",
		fmt.Sprintf("--window-size=%d,%d", DefaultViewportWidth, DefaultViewportHeight),
		targetURL,
	}
	cmd := exec.CommandContext(ctx, info.Path, args...)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch native %s: %w", info.Name, err)
	}
	if err := cmd.Wait(); err != nil {
		// User closing the browser window or context cancellation is normal.
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return nil
}

// OpenVisibleURL opens targetURL in a clean, zero-CDP native Chrome/Edge window
// sharing ggClaim's persistent profile until the user closes the window.
func (m *Manager) OpenVisibleURL(ctx context.Context, targetURL string) error {
	return m.OpenNativeBrowser(ctx, targetURL)
}

// SaveScreenshot writes a PNG screenshot to dir/<subdir>/<safeName>.png and returns the path.
func SaveScreenshot(page *rod.Page, baseDir, subdir, name string, fullPage bool) (string, error) {
	if page == nil || strings.TrimSpace(baseDir) == "" {
		return "", nil
	}
	dir := filepath.Join(baseDir, subdir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	safe := Filenamify(name)
	if !strings.HasSuffix(strings.ToLower(safe), ".png") {
		safe += ".png"
	}
	dest := filepath.Join(dir, safe)
	data, err := page.Screenshot(fullPage, &proto.PageCaptureScreenshot{
		Format: proto.PageCaptureScreenshotFormatPng,
	})
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(dest, data, 0o644); err != nil {
		return "", err
	}
	return dest, nil
}

// Filenamify strips characters illegal in Windows filenames.
func Filenamify(s string) string {
	s = strings.ReplaceAll(s, ":", ".")
	s = reUnsafeFilename.ReplaceAllString(s, "_")
	s = strings.Trim(s, " .")
	if s == "" {
		return "capture"
	}
	return s
}
