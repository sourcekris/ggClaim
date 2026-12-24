package epic

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"

	"github.com/sourcekris/ggClaim/internal/browser"
	"github.com/sourcekris/ggClaim/internal/storage"
	"github.com/sourcekris/ggClaim/internal/store"
)

// Provider implements store.Provider for the Epic Games Store.
type Provider struct {
	browser *browser.Manager
	region  string
}

// NewProvider creates an Epic Games Store provider backed by br.
func NewProvider(br *browser.Manager, region string) *Provider {
	return &Provider{browser: br, region: region}
}

func (p *Provider) ID() store.StoreID { return store.StoreEpic }
func (p *Provider) Name() string      { return "Epic Games" }
func (p *Provider) Aliases() []string { return []string{"egs", "epic-games", "epicgames"} }

func (p *Provider) FetchFreeGames(ctx context.Context) ([]store.Game, error) {
	return FetchCatalog(ctx, nil, p.region)
}

func (p *Provider) CheckSession(ctx context.Context, opts store.ClaimOptions) (store.SessionState, error) {
	state := store.SessionState{
		Store:     store.StoreEpic,
		StoreName: p.Name(),
		CheckedAt: time.Now(),
	}
	if p.browser == nil {
		state.Error = "browser manager not configured"
		return state, fmt.Errorf("%s", state.Error)
	}

	emitProgress(opts, store.LogInfo, "Checking Epic Games persistent browser session...")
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

	page, err := p.openFreeGamesPage(ctx, sess)
	if err != nil {
		state.Error = err.Error()
		return state, err
	}

	loggedIn, user, err := detectEpicSession(page, 25*time.Second)
	if err != nil {
		state.Error = err.Error()
		return state, err
	}
	state.LoggedIn = loggedIn
	state.Username = user
	state.CheckedAt = time.Now()
	if loggedIn {
		emitProgress(opts, store.LogOK, fmt.Sprintf("Signed in as %s", user))
	} else {
		emitProgress(opts, store.LogWarn, "Not signed in to Epic Games Store")
	}
	return state, nil
}

// Login opens a clean, unmodified system Chrome/Edge window (no CDP debugger or
// automation attached) using ggClaim's isolated persistent profile so Epic Games
// sign-in and any hCaptcha/2FA prompts work cleanly. Once you close the browser
// window, ggClaim verifies and saves the active session status.
func (p *Provider) Login(ctx context.Context, opts store.ClaimOptions) (store.SessionState, error) {
	state := store.SessionState{
		Store:     store.StoreEpic,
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

	emitProgress(opts, store.LogInfo, "Opening clean Chrome/Edge (no automation attached) for Epic Games sign-in...")
	emitProgress(opts, store.LogInfo, "Sign in to Epic Games, then close the browser window to continue.")
	if err := p.browser.OpenNativeBrowser(loginCtx, LoginBaseURL); err != nil {
		state.Error = err.Error()
		return state, err
	}

	emitProgress(opts, store.LogInfo, "Browser closed — verifying saved Epic Games session...")
	verifyOpts := opts
	verifyOpts.ShowBrowser = false
	verifyCtx, vCancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer vCancel()
	return p.CheckSession(verifyCtx, verifyOpts)
}

func (p *Provider) openFreeGamesPage(ctx context.Context, sess *browser.Session) (*rod.Page, error) {
	// Mirror epic-games.js cookie preloads (dismiss cookie banner & 18+ age gate).
	acceptedAt := time.Now().Add(-5 * 24 * time.Hour).UTC().Format(time.RFC3339)
	_ = sess.SetCookies([]*proto.NetworkCookieParam{
		{
			Name:   "OptanonAlertBoxClosed",
			Value:  acceptedAt,
			Domain: ".epicgames.com",
			Path:   "/",
		},
		{
			Name:   "HasAcceptedAgeGates",
			Value:  "USK:9007199254740991,general:18,EPIC SUGGESTED RATING:18",
			Domain: "store.epicgames.com",
			Path:   "/",
		},
	})

	page, err := sess.NewPage(ctx)
	if err != nil {
		return nil, err
	}
	if err := page.Navigate(StoreFreeURL); err != nil {
		return nil, fmt.Errorf("navigate epic free-games: %w", err)
	}
	_ = page.WaitDOMStable(600*time.Millisecond, 0.15)
	return page, nil
}

// detectEpicSession inspects Epic's <egs-navigation> web component attributes
// (isloggedin="true", displayname="...") matching epic-games.js.
func detectEpicSession(page *rod.Page, timeout time.Duration) (bool, string, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := page.Eval(`() => {
			const nav = document.querySelector('egs-navigation');
			if (nav) {
				const attr = nav.getAttribute('isloggedin');
				if (attr === 'true') {
					const dn = nav.getAttribute('displayname') || '';
					return { state: 'in', user: dn === 'null' ? '' : dn };
				}
				if (attr === 'false') {
					return { state: 'out', user: '' };
				}
			}
			// Fallback check for newer header markup.
			const signIn = document.querySelector('a[href*="/id/login"], [data-testid="sign-in-button"]');
			if (signIn) {
				return { state: 'out', user: '' };
			}
			return { state: 'loading', user: '' };
		}`)
		if err == nil {
			st := res.Value.Get("state").Str()
			if st == "in" {
				return true, strings.TrimSpace(res.Value.Get("user").Str()), nil
			}
			if st == "out" {
				return false, "", nil
			}
		}
		time.Sleep(400 * time.Millisecond)
	}
	return false, "", fmt.Errorf("timed out detecting Epic Games login state")
}

func (p *Provider) performLoginOnPage(ctx context.Context, page *rod.Page, opts store.ClaimOptions, isHeadless bool) (string, error) {
	if err := page.Navigate(LoginBaseURL); err != nil {
		return "", fmt.Errorf("navigate epic login: %w", err)
	}
	_ = page.WaitDOMStable(500*time.Millisecond, 0.2)

	if opts.Credentials.Email != "" && opts.Credentials.Password != "" {
		emitProgress(opts, store.LogInfo, "Submitting saved DPAPI credentials to Epic Games login...")
		if emailEl, err := page.Timeout(15 * time.Second).Element("#email"); err == nil {
			_ = emailEl.SelectAllText()
			_ = emailEl.Input(opts.Credentials.Email)
		}
		// Handle both single-step (email+password) and two-step (email -> Continue -> password) flows.
		passEl, err := page.Timeout(3 * time.Second).Element("#password")
		if err != nil {
			if btn, err2 := page.Timeout(5 * time.Second).Element(`button[type="submit"], #continue`); err2 == nil {
				_ = btn.Click(proto.InputMouseButtonLeft, 1)
				passEl, err = page.Timeout(15 * time.Second).Element("#password")
			}
		}
		if err == nil && passEl != nil {
			_ = passEl.SelectAllText()
			_ = passEl.Input(opts.Credentials.Password)
			if submitBtn, err := page.Timeout(10 * time.Second).Element(`button[type="submit"]`); err == nil {
				_ = submitBtn.Click(proto.InputMouseButtonLeft, 1)
			}
		}
	} else {
		if isHeadless {
			emitAction(opts, "login", "", LoginBaseURL, "Epic Games session expired — sign in via visible browser")
			return "", fmt.Errorf("Epic Games session expired (no saved DPAPI credentials for headless re-login)")
		}
		emitProgress(opts, store.LogInfo, "Complete Epic Games sign-in in the open browser window...")
	}

	notifiedCaptcha := false
	notifiedMFA := false
	submittedTOTP := false
	ticker := time.NewTicker(600 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("Epic login timed out: %w", ctx.Err())
		case <-ticker.C:
			info, err := page.Info()
			if err != nil {
				continue
			}
			curURL := info.URL

			// Redirected back to store.epicgames.com -> verify logged-in navigation.
			if strings.HasPrefix(curURL, "https://store.epicgames.com") {
				if ok, user, _ := detectEpicSession(page, 6*time.Second); ok {
					return user, nil
				}
			}

			// Detect MFA page (/id/login/mfa) and auto-fill TOTP if saved in DPAPI vault.
			if strings.Contains(curURL, "/id/login/mfa") {
				if !submittedTOTP && opts.Credentials.OTPSecret != "" {
					code, err := storage.GenerateTOTP(opts.Credentials.OTPSecret, time.Now())
					if err == nil {
						if codeInput, err := page.Timeout(5 * time.Second).Element(`input[name="code-input-0"]`); err == nil {
							emitProgress(opts, store.LogInfo, "Submitting RFC 6238 TOTP code from DPAPI vault...")
							_ = codeInput.Input(code)
							time.Sleep(250 * time.Millisecond)
							if btn, err := page.Timeout(5 * time.Second).Element(`button[type="submit"]`); err == nil {
								_ = btn.Click(proto.InputMouseButtonLeft, 1)
							}
							submittedTOTP = true
						}
					}
				} else if !notifiedMFA && opts.Credentials.OTPSecret == "" {
					notifiedMFA = true
					msg := "Epic Games 2FA security code required — enter code in the visible browser"
					emitProgress(opts, store.LogWarn, msg)
					emitAction(opts, "mfa", "", curURL, msg)
					if isHeadless {
						return "", fmt.Errorf("%s", msg)
					}
				}
			}

			// Detect hCaptcha / verification challenge (never bypass; alert user).
			if !notifiedCaptcha {
				hasCap, _, _ := page.Has(`.h_captcha_challenge iframe, iframe[src*="hcaptcha"]`)
				if hasCap {
					notifiedCaptcha = true
					msg := "Epic Games requested CAPTCHA verification during login — please complete it in the browser"
					emitProgress(opts, store.LogWarn, msg)
					emitAction(opts, "captcha", "", LoginBaseURL, msg)
					if isHeadless {
						return "", fmt.Errorf("%s", msg)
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
			Store:     store.StoreEpic,
			Level:     lvl,
			Message:   msg,
		})
	}
}

func emitAction(opts store.ClaimOptions, kind, gameTitle, u, msg string) {
	if opts.OnActionNeeded != nil {
		opts.OnActionNeeded(store.ActionEvent{
			Store:     store.StoreEpic,
			Kind:      kind,
			GameTitle: gameTitle,
			URL:       u,
			Message:   msg,
			Timestamp: time.Now(),
		})
	}
}
