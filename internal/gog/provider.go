package gog

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"

	"github.com/sourcekris/ggClaim/internal/browser"
	"github.com/sourcekris/ggClaim/internal/store"
)

// Provider implements store.Provider for GOG.com.
type Provider struct {
	browser *browser.Manager
}

// NewProvider creates a GOG.com storefront provider backed by br.
func NewProvider(br *browser.Manager) *Provider {
	return &Provider{browser: br}
}

func (p *Provider) ID() store.StoreID { return store.StoreGOG }
func (p *Provider) Name() string      { return "GOG.com" }
func (p *Provider) Aliases() []string { return []string{"gog.com", "goodoldgames"} }

func (p *Provider) FetchFreeGames(ctx context.Context) ([]store.Game, error) {
	return FetchGiveaway(ctx, nil)
}

func (p *Provider) CheckSession(ctx context.Context, opts store.ClaimOptions) (store.SessionState, error) {
	state := store.SessionState{
		Store:     store.StoreGOG,
		StoreName: p.Name(),
		CheckedAt: time.Now(),
	}
	if p.browser == nil {
		state.Error = "browser manager not configured"
		return state, fmt.Errorf("%s", state.Error)
	}

	emitProgress(opts, store.LogInfo, "Checking GOG.com persistent browser session...")
	sess, err := p.browser.Open(ctx, browser.LaunchOptions{
		Headless: !opts.ShowBrowser,
		Width:    browser.DefaultViewportWidth,
		Height:   browser.DefaultViewportHeight,
	})
	if err != nil {
		state.Error = err.Error()
		return state, err
	}
	defer sess.Close()

	page, err := p.openHome(ctx, sess)
	if err != nil {
		state.Error = err.Error()
		return state, err
	}

	loggedIn, username, err := detectSignedInUser(page, 20*time.Second)
	if err != nil {
		state.Error = err.Error()
		return state, err
	}
	state.LoggedIn = loggedIn
	state.Username = username
	state.CheckedAt = time.Now()
	if loggedIn {
		emitProgress(opts, store.LogOK, fmt.Sprintf("Signed in as %s", username))
	} else {
		emitProgress(opts, store.LogWarn, "Not signed in to GOG.com")
	}
	return state, nil
}

// Login opens a clean, unmodified system Chrome/Edge window (no CDP debugger or
// automation attached) using ggClaim's isolated persistent profile so GOG sign-in,
// email 2FA, and any reCAPTCHA prompts work cleanly. Once you close the browser
// window, ggClaim verifies and saves the active session status.
func (p *Provider) Login(ctx context.Context, opts store.ClaimOptions) (store.SessionState, error) {
	state := store.SessionState{
		Store:     store.StoreGOG,
		StoreName: p.Name(),
		CheckedAt: time.Now(),
	}
	if p.browser == nil {
		return state, fmt.Errorf("browser manager not configured")
	}

	loginTimeout := opts.LoginTimeout
	if loginTimeout <= 0 {
		loginTimeout = 5 * time.Minute
	}
	loginCtx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()

	emitProgress(opts, store.LogInfo, "Opening clean Chrome/Edge (no automation attached) for GOG.com sign-in...")
	emitProgress(opts, store.LogInfo, "Sign in to GOG.com, then close the browser window to continue.")
	if err := p.browser.OpenNativeBrowser(loginCtx, StoreHomeURL); err != nil {
		state.Error = err.Error()
		return state, err
	}

	emitProgress(opts, store.LogInfo, "Browser closed — verifying saved GOG.com session...")
	verifyOpts := opts
	verifyOpts.ShowBrowser = false
	verifyCtx, vCancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer vCancel()
	return p.CheckSession(verifyCtx, verifyOpts)
}

func (p *Provider) openHome(ctx context.Context, sess *browser.Session) (*rod.Page, error) {
	// Preload CookieConsent to avoid cookie banner obscuring layout (mirrors gog.js).
	_ = sess.SetCookies([]*proto.NetworkCookieParam{
		{
			Name:   "CookieConsent",
			Value:  CookieConsentValue,
			Domain: "www.gog.com",
			Path:   "/",
		},
	})
	page, err := sess.NewPage(ctx)
	if err != nil {
		return nil, err
	}
	if err := page.Navigate(StoreHomeURL); err != nil {
		return nil, fmt.Errorf("navigate gog.com: %w", err)
	}
	_ = page.WaitDOMStable(500*time.Millisecond, 0.15)
	return page, nil
}

// detectSignedInUser checks GOG's authoritative same-origin /userData.json API
// from inside the browser page (using the profile's real session cookies), with a
// DOM fallback for #menuUsername / Sign in.
func detectSignedInUser(page *rod.Page, timeout time.Duration) (bool, string, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := page.Eval(`async () => {
			try {
				const resp = await fetch('/userData.json', { credentials: 'include', cache: 'no-store' });
				if (resp.ok) {
					const data = await resp.json();
					if (data && typeof data.isLoggedIn === 'boolean') {
						const name = (data.username || data.galaxyUserId || data.userId || '').toString().trim();
						return { state: data.isLoggedIn ? 'in' : 'out', user: name };
					}
				}
			} catch (_) {}

			const u = document.querySelector('#menuUsername, [hook-test="menuUsername"], .menu-username');
			if (u && u.textContent && u.textContent.trim().length > 0) {
				return { state: 'in', user: u.textContent.trim() };
			}
			const links = Array.from(document.querySelectorAll('a, button'));
			const signIn = links.find(el => {
				const t = (el.textContent || '').trim().toLowerCase();
				if (t !== 'sign in') return false;
				const r = el.getBoundingClientRect();
				return r.width > 0 && r.height > 0;
			});
			if (signIn) {
				return { state: 'out', user: '' };
			}
			return { state: 'loading', user: '' };
		}`)
		if err == nil {
			st := res.Value.Get("state").Str()
			if st == "in" {
				user := strings.TrimSpace(res.Value.Get("user").Str())
				if user == "" {
					user = "GOG User"
				}
				return true, user, nil
			}
			if st == "out" {
				return false, "", nil
			}
		}
		time.Sleep(400 * time.Millisecond)
	}
	return false, "", fmt.Errorf("timed out waiting for GOG session state")
}

// performLoginOnPage clicks "Sign in", optionally fills DPAPI credentials inside
// #GalaxyAccountsFrameContainer iframe, and waits for #menuUsername.
func (p *Provider) performLoginOnPage(ctx context.Context, page *rod.Page, opts store.ClaimOptions, isHeadless bool) (string, error) {
	// Click visible "Sign in" trigger to open GOG Galaxy Accounts iframe.
	_, _ = page.Eval(`() => {
		const links = Array.from(document.querySelectorAll('a, button'));
		const signIn = links.find(el => (el.textContent || '').trim().toLowerCase() === 'sign in' && el.getBoundingClientRect().width > 0);
		if (signIn) signIn.click();
	}`)

	if opts.Credentials.Email != "" && opts.Credentials.Password != "" {
		emitProgress(opts, store.LogInfo, "Submitting saved DPAPI credentials to GOG login iframe...")
		if frameEl, err := page.Timeout(15 * time.Second).Element("#GalaxyAccountsFrameContainer iframe"); err == nil {
			if frame, err := frameEl.Frame(); err == nil {
				// Click "Change account" if GOG cached another email.
				if logoutLink, err := frame.Timeout(2 * time.Second).Element(`a[href="/logout"]`); err == nil {
					_ = logoutLink.Click(proto.InputMouseButtonLeft, 1)
					time.Sleep(400 * time.Millisecond)
				}
				if userInput, err := frame.Timeout(10 * time.Second).Element("#login_username"); err == nil {
					_ = userInput.SelectAllText()
					_ = userInput.Input(opts.Credentials.Email)
				}
				if passInput, err := frame.Timeout(10 * time.Second).Element("#login_password"); err == nil {
					_ = passInput.SelectAllText()
					_ = passInput.Input(opts.Credentials.Password)
				}
				if submitBtn, err := frame.Timeout(10 * time.Second).Element("#login_login"); err == nil {
					_ = submitBtn.Click(proto.InputMouseButtonLeft, 1)
				}
			}
		}
	} else {
		if isHeadless {
			emitAction(opts, "login", "", StoreHomeURL, "GOG session expired — sign in via visible browser")
			return "", fmt.Errorf("GOG session expired (no saved DPAPI credentials for headless re-login)")
		}
		emitProgress(opts, store.LogInfo, "Complete GOG.com sign-in in the open browser window...")
	}

	// Poll for completion while watching for GOG email 2FA or reCAPTCHA prompts.
	notified2FA := false
	notifiedCaptcha := false
	ticker := time.NewTicker(600 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("GOG login timed out: %w", ctx.Err())
		case <-ticker.C:
			// Check if signed in now via /userData.json or navbar DOM.
			if ok, user, _ := detectSignedInUser(page, 2*time.Second); ok {
				return user, nil
			}

			// Inspect login iframe for 2FA or captcha challenges (never bypass).
			if frameEl, err := page.Timeout(1 * time.Second).Element("#GalaxyAccountsFrameContainer iframe"); err == nil {
				if frame, err := frameEl.Frame(); err == nil {
					if !notified2FA {
						if has2FA, _, _ := frame.Has(`form[name="second_step_authentication"]`); has2FA {
							notified2FA = true
							msg := "GOG Two-Step Verification code required — check your email and enter the 4-digit code in the browser"
							emitProgress(opts, store.LogWarn, msg)
							emitAction(opts, "mfa", "", StoreHomeURL, msg)
							if isHeadless {
								return "", fmt.Errorf("%s", msg)
							}
						}
					}
					if !notifiedCaptcha {
						txt, _ := frame.Eval(`() => document.body ? document.body.innerText : ''`)
						if strings.Contains(strings.ToLower(txt.Value.Str()), "invalid captcha") ||
							strings.Contains(strings.ToLower(txt.Value.Str()), "recaptcha") {
							notifiedCaptcha = true
							msg := "GOG presented a CAPTCHA during login — please complete it in the visible browser"
							emitProgress(opts, store.LogWarn, msg)
							emitAction(opts, "captcha", "", StoreHomeURL, msg)
							if isHeadless {
								return "", fmt.Errorf("%s", msg)
							}
						}
					}
				}
			}
		}
	}
}

func emitProgress(opts store.ClaimOptions, lvl store.LogLevel, msg string) {
	if opts.OnProgress != nil {
		opts.OnProgress(store.LogEvent{
			Timestamp: time.Now(),
			Store:     store.StoreGOG,
			Level:     lvl,
			Message:   msg,
		})
	}
}

func emitAction(opts store.ClaimOptions, kind, gameTitle, u, msg string) {
	if opts.OnActionNeeded != nil {
		opts.OnActionNeeded(store.ActionEvent{
			Store:     store.StoreGOG,
			Kind:      kind,
			GameTitle: gameTitle,
			URL:       u,
			Message:   msg,
			Timestamp: time.Now(),
		})
	}
}
