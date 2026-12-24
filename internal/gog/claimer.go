package gog

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"

	"github.com/sourcekris/ggClaim/internal/browser"
	"github.com/sourcekris/ggClaim/internal/store"
)

// ClaimGame claims the active GOG giveaway (or checks if already owned).
func (p *Provider) ClaimGame(ctx context.Context, game store.Game, opts store.ClaimOptions) (store.ClaimResult, error) {
	results, err := p.ClaimAll(ctx, opts)
	if err != nil {
		return store.ClaimResult{
			Game:      game,
			Status:    store.StatusFailed,
			Message:   err.Error(),
			Timestamp: time.Now(),
		}, err
	}
	if len(results) == 0 {
		return store.ClaimResult{
			Game:      game,
			Status:    store.StatusEnded,
			Message:   "No active GOG giveaway right now",
			Timestamp: time.Now(),
		}, nil
	}
	return results[0], nil
}

// ClaimAll opens GOG.com in the persistent browser profile, ensures authentication,
// checks for an active #giveaway banner, claims via /giveaway/claim, and optionally
// unsubscribes from GOG promotional newsletters (mirroring vogler/free-games-claimer/gog.js).
func (p *Provider) ClaimAll(ctx context.Context, opts store.ClaimOptions) ([]store.ClaimResult, error) {
	if p.browser == nil {
		return nil, fmt.Errorf("browser manager not configured")
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, max(timeout, 3*time.Minute))
	defer cancel()

	emitProgress(opts, store.LogInfo, "Opening GOG.com in isolated browser profile...")
	sess, err := p.browser.Open(runCtx, browser.LaunchOptions{
		Headless: !opts.ShowBrowser,
		Width:    browser.DefaultViewportWidth,
		Height:   browser.DefaultViewportHeight,
	})
	if err != nil {
		return nil, err
	}
	defer sess.Close()

	page, err := p.openHome(runCtx, sess)
	if err != nil {
		return nil, err
	}

	loggedIn, user, err := detectSignedInUser(page, 20*time.Second)
	if err != nil {
		return nil, err
	}
	if !loggedIn {
		if opts.ShowBrowser && (opts.Credentials.Email == "" || opts.Credentials.Password == "") {
			_ = sess.Close()
			emitProgress(opts, store.LogWarn, "GOG.com not signed in — opening clean Chrome/Edge (no automation attached)...")
			emitProgress(opts, store.LogInfo, "Sign in to GOG.com, then close the browser window to resume claiming.")
			if err := p.browser.OpenNativeBrowser(runCtx, StoreHomeURL); err != nil {
				return nil, err
			}
			sess, err = p.browser.Open(runCtx, browser.LaunchOptions{
				Headless: false,
				Width:    browser.DefaultViewportWidth,
				Height:   browser.DefaultViewportHeight,
			})
			if err != nil {
				return nil, err
			}
			defer sess.Close()
			page, err = p.openHome(runCtx, sess)
			if err != nil {
				return nil, err
			}
			loggedIn, user, err = detectSignedInUser(page, 20*time.Second)
			if err != nil || !loggedIn {
				return nil, fmt.Errorf("GOG.com still not signed in after browser closed")
			}
		} else {
			emitProgress(opts, store.LogWarn, "GOG.com session not signed in; attempting login...")
			user, err = p.performLoginOnPage(runCtx, page, opts, !opts.ShowBrowser)
			if err != nil {
				return nil, err
			}
		}
	}
	emitProgress(opts, store.LogOK, fmt.Sprintf("Signed in to GOG.com as %s", user))

	// Check for #giveaway banner on the live DOM.
	hasBanner, _, _ := page.Has("#giveaway")
	if !hasBanner {
		emitProgress(opts, store.LogInfo, "Currently no active GOG.com giveaway")
		return nil, nil
	}

	title, gameURL, err := extractLiveGiveaway(page)
	if err != nil {
		shot, _ := browser.SaveScreenshot(page, opts.ScreenshotsDir, "gog", "failed_giveaway_parse_"+time.Now().Format("20060102_150405"), false)
		res := store.ClaimResult{
			Game:           store.Game{ID: "gog-giveaway", Store: store.StoreGOG, Title: "GOG Giveaway", URL: StoreHomeURL},
			Account:        user,
			Status:         store.StatusFailed,
			Message:        err.Error(),
			ScreenshotPath: shot,
			Timestamp:      time.Now(),
		}
		return []store.ClaimResult{res}, nil
	}

	game := store.Game{
		ID:            SlugifyTitle(title),
		Store:         store.StoreGOG,
		Title:         title,
		URL:           gameURL,
		OriginalPrice: "Giveaway",
		Status:        store.StatusAvailable,
	}
	emitProgress(opts, store.LogInfo, fmt.Sprintf("Active GOG giveaway: %s", title))

	if opts.DryRun {
		emitProgress(opts, store.LogInfo, "Dry-run enabled — skipping /giveaway/claim")
		return []store.ClaimResult{{
			Game:      game,
			Account:   user,
			Status:    store.StatusSkipped,
			Message:   "Dry-run skipped claim request",
			Timestamp: time.Now(),
		}}, nil
	}

	// Capture banner screenshot before claiming (mirrors gog.js).
	var shotPath string
	if bannerEl, err := page.Timeout(5 * time.Second).Element("#giveaway"); err == nil {
		if raw, err := bannerEl.Screenshot(proto.PageCaptureScreenshotFormatPng, 0); err == nil && opts.ScreenshotsDir != "" {
			shotPath, _ = saveRawPNG(opts.ScreenshotsDir, "gog", title, raw)
		}
	}

	// Navigate directly to GOG's auto-claim JSON endpoint (mirrors gog.js).
	emitProgress(opts, store.LogInfo, "Calling https://www.gog.com/giveaway/claim...")
	if err := page.Navigate(GiveawayClaimURL); err != nil {
		return nil, fmt.Errorf("navigate gog claim endpoint: %w", err)
	}
	_ = page.WaitLoad()

	bodyText, err := page.Eval(`() => document.body ? document.body.innerText.trim() : ''`)
	if err != nil {
		return nil, fmt.Errorf("read gog claim response: %w", err)
	}

	status, msg := ParseClaimResponse(bodyText.Value.Str())
	switch status {
	case store.StatusClaimed:
		emitProgress(opts, store.LogOK, fmt.Sprintf("Claimed %s successfully!", title))
	case store.StatusInLibrary:
		emitProgress(opts, store.LogInfo, fmt.Sprintf("%s is already in library", title))
	case store.StatusLoginRequired:
		emitProgress(opts, store.LogWarn, msg)
		emitAction(opts, "login", title, StoreHomeURL, msg)
	default:
		emitProgress(opts, store.LogWarn, fmt.Sprintf("GOG claim response: %s", msg))
		if failShot, err := browser.SaveScreenshot(page, opts.ScreenshotsDir, "gog", "failed_"+title, false); err == nil && failShot != "" {
			shotPath = failShot
		}
	}

	// Unsubscribe from GOG promotional newsletters after a fresh claim if enabled (mirrors gog.js).
	if status == store.StatusClaimed && opts.UnsubscribeNewsletter {
		if err := unsubscribeNewsletters(page, opts); err != nil {
			emitProgress(opts, store.LogWarn, fmt.Sprintf("Newsletter opt-out skipped: %v", err))
		}
	}

	game.Status = status
	return []store.ClaimResult{{
		Game:           game,
		Account:        user,
		Status:         status,
		Message:        msg,
		ScreenshotPath: shotPath,
		Timestamp:      time.Now(),
	}}, nil
}

// ParseClaimResponse interprets the raw JSON body returned by https://www.gog.com/giveaway/claim.
// Expected bodies from gog.js:
//   - `{}` -> claimed
//   - `{"message":"Already claimed"}` -> existed (in library)
//   - `{"message":"Unauthorized"}` -> login required
//   - `{"message":"Giveaway has ended"}` -> ended
func ParseClaimResponse(raw string) (store.GameStatus, string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "{}" {
		return store.StatusClaimed, "Claimed successfully"
	}
	var payload struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal([]byte(trimmed), &payload); err == nil && strings.TrimSpace(payload.Message) != "" {
		msg := strings.TrimSpace(payload.Message)
		switch strings.ToLower(msg) {
		case "already claimed":
			return store.StatusInLibrary, "Already in library"
		case "unauthorized":
			return store.StatusLoginRequired, "Unauthorized — GOG session expired"
		case "giveaway has ended":
			return store.StatusEnded, "Giveaway has ended"
		default:
			return store.StatusFailed, msg
		}
	}
	if trimmed == "" {
		return store.StatusFailed, "Empty response from GOG claim endpoint"
	}
	return store.StatusFailed, fmt.Sprintf("Unexpected GOG response: %s", trimmed)
}

func extractLiveGiveaway(page *rod.Page) (title, gameURL string, err error) {
	res, err := page.Eval(`() => {
		const banner = document.querySelector('#giveaway');
		if (!banner) return { header: '', href: '' };
		const hdr = document.querySelector('.giveaway__content-header');
		const link = banner.querySelector('a');
		return {
			header: hdr ? (hdr.innerText || hdr.textContent || '').trim() : (banner.innerText || '').trim(),
			href: link ? (link.getAttribute('href') || '') : ''
		};
	}`)
	if err != nil {
		return "", "", fmt.Errorf("read #giveaway banner: %w", err)
	}
	header := res.Value.Get("header").Str()
	href := strings.TrimSpace(res.Value.Get("href").Str())

	title, _ = ParseGiveawayHeader(header)
	if title == "" {
		return "", "", fmt.Errorf("could not parse game title from GOG giveaway header: %q", header)
	}
	gameURL = StoreHomeURL
	if href != "" {
		if strings.HasPrefix(href, "/") {
			gameURL = "https://www.gog.com" + href
		} else {
			gameURL = href
		}
	}
	return title, gameURL, nil
}

func unsubscribeNewsletters(page *rod.Page, opts store.ClaimOptions) error {
	emitProgress(opts, store.LogInfo, "Unsubscribing from GOG promotional newsletters...")
	if err := page.Navigate(SubscriptionsURL); err != nil {
		return err
	}
	_ = page.WaitDOMStable(600*time.Millisecond, 0.15)
	_, err := page.Eval(`() => {
		const targets = [
			'marketing communications through trusted partners',
			'promotions and hot deals'
		];
		const items = Array.from(document.querySelectorAll('li'));
		for (const li of items) {
			const txt = (li.innerText || '').toLowerCase();
			if (targets.some(t => txt.includes(t))) {
				const cb = li.querySelector('input[type="checkbox"]');
				const lbl = li.querySelector('label');
				if (cb && cb.checked) {
					if (lbl) lbl.click();
					else cb.click();
				}
			}
		}
	}`)
	if err == nil {
		time.Sleep(600 * time.Millisecond)
		emitProgress(opts, store.LogOK, "Unsubscribed from GOG promotional newsletters")
	}
	return err
}
