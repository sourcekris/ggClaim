package epic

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

// ClaimGame opens the isolated persistent browser and claims a single Epic Games offer.
func (p *Provider) ClaimGame(ctx context.Context, game store.Game, opts store.ClaimOptions) (store.ClaimResult, error) {
	if p.browser == nil {
		return store.ClaimResult{Game: game, Status: store.StatusFailed, Message: "browser manager not configured", Timestamp: time.Now()}, fmt.Errorf("browser manager not configured")
	}
	if game.URL == "" || game.URL == StoreFreeURL {
		results, err := p.ClaimAll(ctx, opts)
		if err != nil {
			return store.ClaimResult{Game: game, Status: store.StatusFailed, Message: err.Error(), Timestamp: time.Now()}, err
		}
		for _, r := range results {
			if strings.EqualFold(r.Game.Title, game.Title) || r.Game.ID == game.ID {
				return r, nil
			}
		}
		if len(results) > 0 {
			return results[0], nil
		}
		return store.ClaimResult{Game: game, Status: store.StatusEnded, Message: "Offer is no longer active", Timestamp: time.Now()}, nil
	}

	runCtx, cancel := context.WithTimeout(ctx, max(opts.Timeout, 4*time.Minute))
	defer cancel()

	sess, page, user, err := p.openSignedInSession(runCtx, opts)
	if err != nil {
		return store.ClaimResult{Game: game, Status: store.StatusLoginRequired, Message: err.Error(), Timestamp: time.Now()}, err
	}
	defer sess.Close()

	// Check user's Epic library directly via GraphQL before opening the product page.
	if lib, err := FetchLibrary(page); err == nil && lib.Total > 0 {
		emitProgress(opts, store.LogInfo, fmt.Sprintf("Loaded Epic library (%d items) — checking ownership...", lib.Total))
		if owned, realTitle := ResolveOfferOwned(page, lib, game.Title, urlSlugTail(game.URL), game.Namespace, game.CatalogItemIDs); owned {
			if realTitle != "" {
				game.Title = realTitle
			}
			game.Status = store.StatusInLibrary
			emitProgress(opts, store.LogOK, fmt.Sprintf("'%s' is already in your Epic library!", game.Title))
			return store.ClaimResult{
				Game:      game,
				Account:   user,
				Status:    store.StatusInLibrary,
				Message:   "Already in library (verified via Epic library)",
				Timestamp: time.Now(),
			}, nil
		}
	}

	queue := []string{game.URL}
	seen := map[string]int{}
	var last store.ClaimResult
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		if seen[u] >= 2 {
			continue
		}
		seen[u]++

		res, extraURLs := p.claimSingleURL(runCtx, page, user, u, opts)
		last = res
		if len(extraURLs) > 0 && !opts.DryRun {
			queue = append(queue, extraURLs...)
		}
	}
	// Wait for the CDP session to close cleanly before any zero-CDP handoff.
	var captchaTarget *store.Game
	if last.Status == store.StatusCaptchaNeeded && (opts.ShowBrowser || opts.AutoOpenOnCaptcha) {
		g := last.Game
		captchaTarget = &g
	}
	_ = sess.Close()
	if captchaTarget != nil {
		if p.HandoffAndVerify(runCtx, *captchaTarget, opts) {
			last.Status = store.StatusClaimed
			last.Message = "Claimed via Epic Games Launcher / browser (verified in Epic library)"
		} else {
			last.Message = "Waiting for completion in Epic Games Launcher / browser"
		}
	}
	return last, nil
}

// ClaimAll discovers all active free games on Epic Games Store (via live DOM "Free Now"
// cards with public API fallback) and claims each one, mirroring vogler/free-games-claimer/epic-games.js.
func (p *Provider) ClaimAll(ctx context.Context, opts store.ClaimOptions) ([]store.ClaimResult, error) {
	if p.browser == nil {
		return nil, fmt.Errorf("browser manager not configured")
	}

	runCtx, cancel := context.WithTimeout(ctx, max(opts.Timeout, 5*time.Minute))
	defer cancel()

	sess, page, user, err := p.openSignedInSession(runCtx, opts)
	if err != nil {
		return nil, err
	}
	defer sess.Close()

	// Fetch the user's owned Epic library via GraphQL once so already-owned games
	// are detected instantaneously without navigating to checkout.
	lib, libErr := FetchLibrary(page)
	if libErr == nil && lib != nil && lib.Total > 0 {
		emitProgress(opts, store.LogInfo, fmt.Sprintf("Loaded Epic library (%d owned items)", lib.Total))
	}

	// Fetch public catalog metadata too so we know titles/namespaces/itemIDs for URL matching.
	catalogByURL := map[string]store.Game{}
	if catalogGames, err := FetchCatalog(runCtx, nil, p.region); err == nil {
		for _, g := range catalogGames {
			if !g.Upcoming && g.URL != "" {
				catalogByURL[strings.ToLower(urlSlugTail(g.URL))] = g
			}
		}
	}

	// Collect active "Free Now" URLs from the live page (same primary strategy as epic-games.js),
	// falling back to our public freeGamesPromotions API if DOM cards lag.
	urls := collectFreeNowURLs(page, 12*time.Second)
	if len(urls) == 0 {
		emitProgress(opts, store.LogInfo, "No DOM 'Free Now' cards detected; checking Epic public catalog API...")
		for _, g := range catalogByURL {
			if g.URL != "" && g.URL != StoreFreeURL {
				urls = append(urls, g.URL)
			}
		}
	}

	if len(urls) == 0 {
		emitProgress(opts, store.LogInfo, "No active Epic Games free offers found in your region")
		return nil, nil
	}

	emitProgress(opts, store.LogInfo, fmt.Sprintf("Found %d active Epic free offer(s)", len(urls)))

	var results []store.ClaimResult
	seen := map[string]int{}
	for len(urls) > 0 {
		u := urls[0]
		urls = urls[1:]
		if seen[u] >= 2 {
			continue
		}
		seen[u]++

		slug := urlSlugTail(u)
		meta := catalogByURL[strings.ToLower(slug)]
		if meta.ID == "" {
			meta = store.Game{ID: slug, Store: store.StoreEpic, Title: slug, URL: u}
		}

		// Fast path: skip checkout immediately if already present in the user's Epic library!
		if lib != nil && lib.Total > 0 {
			if owned, realTitle := ResolveOfferOwned(page, lib, meta.Title, slug, meta.Namespace, meta.CatalogItemIDs); owned {
				if realTitle != "" {
					meta.Title = realTitle
				}
				meta.Status = store.StatusInLibrary
				emitProgress(opts, store.LogOK, fmt.Sprintf("'%s' is already in your Epic library — skipping checkout", meta.Title))
				results = append(results, store.ClaimResult{
					Game:      meta,
					Account:   user,
					Status:    store.StatusInLibrary,
					Message:   "Already in library (verified via Epic library)",
					Timestamp: time.Now(),
				})
				continue
			}
		}

		res, extraURLs := p.claimSingleURL(runCtx, page, user, u, opts)
		results = append(results, res)
		if len(extraURLs) > 0 && !opts.DryRun {
			urls = append(urls, extraURLs...)
		}
	}
	// If interactive (--show) or AutoOpenOnCaptcha is enabled and any game triggered hCaptcha,
	// close the CDP browser and hand off to clean zero-CDP Chrome so hCaptcha accepts manual answers.
	if opts.ShowBrowser || opts.AutoOpenOnCaptcha {
		var captchaIdxs []int
		for i, r := range results {
			if r.Status == store.StatusCaptchaNeeded && r.Game.URL != "" {
				captchaIdxs = append(captchaIdxs, i)
			}
		}
		if len(captchaIdxs) > 0 {
			_ = sess.Close()
			for _, idx := range captchaIdxs {
				g := results[idx].Game
				if p.HandoffAndVerify(runCtx, g, opts) {
					results[idx].Status = store.StatusClaimed
					results[idx].Message = "Claimed via Epic Games Launcher / browser (verified in Epic library)"
				} else {
					results[idx].Message = "Waiting for completion in Epic Games Launcher / browser"
				}
			}
		}
	}
	return results, nil
}

func (p *Provider) openSignedInSession(ctx context.Context, opts store.ClaimOptions) (*browser.Session, *rod.Page, string, error) {
	emitProgress(opts, store.LogInfo, "Opening Epic Games Store in isolated browser profile...")
	sess, err := p.browser.Open(ctx, browser.LaunchOptions{
		Headless: !opts.ShowBrowser,
		Width:    browser.DefaultViewportWidth,
		Height:   browser.DefaultViewportHeight,
	})
	if err != nil {
		return nil, nil, "", err
	}

	page, err := p.openFreeGamesPage(ctx, sess)
	if err != nil {
		_ = sess.Close()
		return nil, nil, "", err
	}

	loggedIn, user, err := detectEpicSession(page, 25*time.Second)
	if err != nil {
		_ = sess.Close()
		return nil, nil, "", err
	}
	if !loggedIn {
		// In interactive visible mode without saved DPAPI credentials, close CDP first
		// and use completely unmodified zero-CDP Chrome so hCaptcha accepts human answers.
		if opts.ShowBrowser && (opts.Credentials.Email == "" || opts.Credentials.Password == "") {
			_ = sess.Close()
			emitProgress(opts, store.LogWarn, "Epic Games not signed in — opening clean Chrome/Edge (no automation attached)...")
			emitProgress(opts, store.LogInfo, "Sign in to Epic Games, then close the browser window to resume claiming.")
			if err := p.browser.OpenNativeBrowser(ctx, LoginBaseURL); err != nil {
				return nil, nil, "", err
			}
			sess, err = p.browser.Open(ctx, browser.LaunchOptions{
				Headless: false,
				Width:    browser.DefaultViewportWidth,
				Height:   browser.DefaultViewportHeight,
			})
			if err != nil {
				return nil, nil, "", err
			}
			page, err = p.openFreeGamesPage(ctx, sess)
			if err != nil {
				_ = sess.Close()
				return nil, nil, "", err
			}
			loggedIn, user, err = detectEpicSession(page, 25*time.Second)
			if err != nil || !loggedIn {
				_ = sess.Close()
				return nil, nil, "", fmt.Errorf("Epic Games still not signed in after browser closed")
			}
		} else {
			emitProgress(opts, store.LogWarn, "Epic Games session not signed in; attempting login...")
			user, err = p.performLoginOnPage(ctx, page, opts, !opts.ShowBrowser)
			if err != nil {
				_ = sess.Close()
				return nil, nil, "", err
			}
		}
	}
	emitProgress(opts, store.LogOK, fmt.Sprintf("Signed in to Epic Games as %s", user))
	return sess, page, user, nil
}

func collectFreeNowURLs(page *rod.Page, timeout time.Duration) []string {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := page.Eval(`() => {
			const links = Array.from(document.querySelectorAll('a[href]'));
			const out = [];
			const seen = new Set();
			for (const a of links) {
				const spans = Array.from(a.querySelectorAll('span'));
				const hasFreeNow = spans.some(s => (s.textContent || '').trim().toLowerCase() === 'free now');
				if (!hasFreeNow) continue;
				const href = a.getAttribute('href') || '';
				if (!href) continue;
				const full = href.startsWith('http') ? href : ('https://store.epicgames.com' + href);
				if (!seen.has(full)) {
					seen.add(full);
					out.push(full);
				}
			}
			return out;
		}`)
		if err == nil {
			arr := res.Value.Arr()
			if len(arr) > 0 {
				var urls []string
				for _, v := range arr {
					if s := strings.TrimSpace(v.Str()); s != "" {
						urls = append(urls, s)
					}
				}
				return urls
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	return nil
}

func (p *Provider) claimSingleURL(ctx context.Context, page *rod.Page, user, targetURL string, opts store.ClaimOptions) (store.ClaimResult, []string) {
	gameID := urlSlugTail(targetURL)
	game := store.Game{
		ID:    gameID,
		Store: store.StoreEpic,
		Title: gameID,
		URL:   targetURL,
	}

	fail := func(status store.GameStatus, msg string) store.ClaimResult {
		shot, _ := browser.SaveScreenshot(page, opts.ScreenshotsDir, "epic/failed", gameID+"_"+time.Now().Format("20060102_150405"), true)
		game.Status = status
		return store.ClaimResult{
			Game:           game,
			Account:        user,
			Status:         status,
			Message:        msg,
			ScreenshotPath: shot,
			Timestamp:      time.Now(),
		}
	}

	emitProgress(opts, store.LogInfo, fmt.Sprintf("Opening %s...", targetURL))
	if err := page.Navigate(targetURL); err != nil {
		return fail(store.StatusFailed, fmt.Sprintf("navigate failed: %v", err)), nil
	}
	_ = page.WaitDOMStable(600*time.Millisecond, 0.2)

	// EGS-V2 product pages (/p/...) may need a one-click SSO sync via /id/login/switch-account
	// even when /free-games is already signed in. Sync silently if possible.
	if ensureProductPageSignedIn(page, user, opts) {
		msg := fmt.Sprintf("Epic requested security check for '%s' — complete in clean (zero-CDP) browser", game.Title)
		emitProgress(opts, store.LogWarn, msg)
		emitAction(opts, "captcha", game.Title, game.URL, msg)
		return fail(store.StatusCaptchaNeeded, msg), nil
	}

	// Check immediately if Epic presented a security check / CAPTCHA gate on the page.
	if pageHasCaptchaChallenge(page) {
		msg := fmt.Sprintf("Epic requested security check for '%s' — complete in clean (zero-CDP) browser", game.Title)
		emitProgress(opts, store.LogWarn, msg)
		emitAction(opts, "captcha", game.Title, game.URL, msg)
		return fail(store.StatusCaptchaNeeded, msg), nil
	}

	// Handle mature 18+ age-gate screen if shown despite HasAcceptedAgeGates cookie.
	handleAgeGate(page, opts)

	// Wait for purchase CTA button text (Get / In Library / Owned / Requires Base Game).
	ctaText, err := waitPurchaseCTA(page, 25*time.Second)
	if err != nil {
		return fail(store.StatusFailed, fmt.Sprintf("purchase button not ready: %v", err)), nil
	}

	// Extract title and bundle contents from the loaded page.
	title, isBundle, includes := extractPageTitleAndBundle(page)
	if title != "" {
		game.Title = title
	}
	game.IsBundle = isBundle
	game.BundleIncludes = includes
	if info, err := page.Info(); err == nil && info.URL != "" {
		game.URL = info.URL
		game.ID = urlSlugTail(info.URL)
	}

	emitProgress(opts, store.LogInfo, fmt.Sprintf("Checking '%s' (button: %s)", game.Title, ctaText))

	switch ClassifyCTAButton(ctaText) {
	case store.StatusInLibrary:
		emitProgress(opts, store.LogInfo, fmt.Sprintf("'%s' is already in library", game.Title))
		game.Status = store.StatusInLibrary
		return store.ClaimResult{
			Game:      game,
			Account:   user,
			Status:    store.StatusInLibrary,
			Message:   "Already in library",
			Timestamp: time.Now(),
		}, nil

	case store.StatusNeedsBaseGame:
		emitProgress(opts, store.LogWarn, fmt.Sprintf("'%s' requires base game — looking up Overview link...", game.Title))
		var extras []string
		res, err := page.Eval(`() => {
			const links = Array.from(document.querySelectorAll('a[href]'));
			const ov = links.find(a => (a.textContent || '').trim().toLowerCase() === 'overview');
			return ov ? (ov.getAttribute('href') || '') : '';
		}`)
		if err == nil {
			if href := strings.TrimSpace(res.Value.Str()); href != "" {
				if strings.HasPrefix(href, "/") {
					href = "https://store.epicgames.com" + href
				}
				emitProgress(opts, store.LogInfo, "Queued base game first: "+href)
				extras = []string{href, game.URL}
			}
		}
		game.Status = store.StatusNeedsBaseGame
		return store.ClaimResult{
			Game:      game,
			Account:   user,
			Status:    store.StatusNeedsBaseGame,
			Message:   "Requires base game",
			Timestamp: time.Now(),
		}, extras
	}

	// Click GET CTA button (supports both legacy data-testid="purchase-cta-button"
	// and Epic's 2026 EGS-V2 product page CTA button).
	time.Sleep(50 * time.Millisecond)
	if err := clickPurchaseCTA(page); err != nil {
		return fail(store.StatusFailed, fmt.Sprintf("click GET failed: %v", err)), nil
	}

	// Poll for checkout UI (iframe or inline 2026 EGS-V2 checkout), pre-checkout
	// modals, or Epic's "One more step" security check / hCaptcha modal.
	frame, gotCaptcha, err := waitForCheckoutTarget(ctx, page, opts, 30*time.Second)
	if gotCaptcha {
		msg := fmt.Sprintf("Epic requested security check ('One more step' CAPTCHA) for '%s' — complete in clean browser", game.Title)
		emitProgress(opts, store.LogWarn, msg)
		emitAction(opts, "captcha", game.Title, game.URL, msg)
		return fail(store.StatusCaptchaNeeded, msg), nil
	}
	if err != nil {
		return fail(store.StatusFailed, err.Error()), nil
	}

	// Wait briefly for checkout UI inside checkout surface to populate.
	time.Sleep(1000 * time.Millisecond)

	// Check region unavailability inside checkout iframe.
	if iframeHasText(frame, "unavailable in your region") {
		emitProgress(opts, store.LogWarn, fmt.Sprintf("'%s' is unavailable in your region", game.Title))
		game.Status = store.StatusUnavailable
		return store.ClaimResult{
			Game:      game,
			Account:   user,
			Status:    store.StatusUnavailable,
			Message:   "Unavailable in your region",
			Timestamp: time.Now(),
		}, nil
	}

	// Handle Epic Parental Control PIN if prompted.
	if hasPIN, _, _ := frame.Has(".payment-pin-code"); hasPIN {
		if opts.Credentials.ParentalPIN == "" {
			msg := fmt.Sprintf("Epic Parental Control PIN required for '%s' (configure in F2 Accounts or enter in visible browser)", game.Title)
			emitProgress(opts, store.LogWarn, msg)
			emitAction(opts, "login", game.Title, game.URL, msg)
			if !opts.ShowBrowser {
				return fail(store.StatusLoginRequired, msg), nil
			}
		} else {
			emitProgress(opts, store.LogInfo, "Submitting Epic Parental Control PIN from DPAPI vault...")
			if pinInput, err := frame.Timeout(5 * time.Second).Element("input.payment-pin-code__input"); err == nil {
				_ = pinInput.Input(opts.Credentials.ParentalPIN)
				clickButtonByText(frame, "continue")
				time.Sleep(800 * time.Millisecond)
			}
		}
	}

	if opts.DryRun {
		emitProgress(opts, store.LogInfo, fmt.Sprintf("Dry-run: stopped before Place Order for '%s'", game.Title))
		game.Status = store.StatusSkipped
		return store.ClaimResult{
			Game:      game,
			Account:   user,
			Status:    store.StatusSkipped,
			Message:   "Dry-run skipped Place Order",
			Timestamp: time.Now(),
		}, nil
	}

	// Wait for "Place Order" button to finish loading spinner, then click it (mirrors epic-games.js #84).
	if err := waitAndClickPlaceOrder(frame, 30*time.Second); err != nil {
		return fail(store.StatusFailed, fmt.Sprintf("Place Order failed: %v", err)), nil
	}
	emitProgress(opts, store.LogInfo, fmt.Sprintf("Clicked Place Order for '%s', waiting for confirmation...", game.Title))

	// Poll for EU "I Accept", hCaptcha challenge (never bypass!), checkout error, or "Thanks for your order!".
	deadline := time.Now().Add(75 * time.Second)

	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return fail(store.StatusFailed, ctx.Err().Error()), nil
		default:
		}

		// 1. Order confirmed!
		if pageHasText(page, "thanks for your order") {
			emitProgress(opts, store.LogOK, fmt.Sprintf("Claimed '%s' successfully!", game.Title))
			shot, _ := browser.SaveScreenshot(page, opts.ScreenshotsDir, "epic", game.ID, false)
			game.Status = store.StatusClaimed
			return store.ClaimResult{
				Game:           game,
				Account:        user,
				Status:         store.StatusClaimed,
				Message:        "Claimed successfully",
				ScreenshotPath: shot,
				Timestamp:      time.Now(),
			}, nil
		}

		// 2. EU refund waiver dialog ("I Accept").
		clickButtonByText(frame, "i accept")

		// 3. Detect hCaptcha / "One more step" security check on either page or checkout iframe (NEVER bypass!).
		if pageHasCaptchaChallenge(page) || (frame != page && pageHasCaptchaChallenge(frame)) {
			msg := fmt.Sprintf("Epic requested CAPTCHA for '%s' — complete in clean (zero-CDP) browser", game.Title)
			emitProgress(opts, store.LogWarn, msg)
			emitAction(opts, "captcha", game.Title, game.URL, msg)
			return fail(store.StatusCaptchaNeeded, msg), nil
		}

		// 4. Detect checkout error banner.
		if iframeHasText(frame, "failed to challenge captcha") || iframeHasText(frame, "incorrect response") {
			msg := fmt.Sprintf("Epic checkout CAPTCHA rejected in automated browser for '%s' — complete in clean browser", game.Title)
			emitProgress(opts, store.LogWarn, msg)
			emitAction(opts, "captcha", game.Title, game.URL, msg)
			return fail(store.StatusCaptchaNeeded, msg), nil
		}

		time.Sleep(600 * time.Millisecond)
	}

	return fail(store.StatusFailed, "Timed out waiting for 'Thanks for your order!' confirmation"), nil
}

// ClassifyCTAButton maps Epic's purchase CTA button text into a normalized GameStatus.
func ClassifyCTAButton(btnText string) store.GameStatus {
	t := strings.ToLower(strings.TrimSpace(btnText))
	switch {
	case strings.Contains(t, "in library") || t == "owned":
		return store.StatusInLibrary
	case strings.Contains(t, "requires base game"):
		return store.StatusNeedsBaseGame
	default:
		return store.StatusAvailable
	}
}

func handleAgeGate(page *rod.Page, opts store.ClaimOptions) {
	if hasAge, _, _ := page.Has(`[data-testid="AgeSelect"]`); hasAge {
		emitProgress(opts, store.LogInfo, "Submitting 18+ age gate date...")
		_, _ = page.Eval(`() => {
			const clickSel = s => { const e = document.querySelector(s); if (e) e.click(); };
			clickSel('#month_toggle');
		}`)
		time.Sleep(150 * time.Millisecond)
		clickButtonByText(page, "01")
		_, _ = page.Eval(`() => { const e = document.querySelector('#day_toggle'); if (e) e.click(); }`)
		time.Sleep(150 * time.Millisecond)
		clickButtonByText(page, "01")
		_, _ = page.Eval(`() => { const e = document.querySelector('#year_toggle'); if (e) e.click(); }`)
		time.Sleep(150 * time.Millisecond)
		clickButtonByText(page, "1987")
	}
	if pageHasText(page, "contains mature content") || pageHasText(page, "recommended only for ages") {
		emitProgress(opts, store.LogInfo, "Clicking Continue on mature content gate...")
		clickButtonByText(page, "continue")
		time.Sleep(1500 * time.Millisecond)
	}
}

// ensureProductPageSignedIn syncs EGS-V2 product-page SSO when needed.
// Returns true if Epic presented a CAPTCHA / security check during sync.
func ensureProductPageSignedIn(page *rod.Page, user string, opts store.ClaimOptions) bool {
	if user == "" {
		return false
	}
	res, err := page.Eval(`() => {
		const nav = document.querySelector('egs-navigation');
		if (!nav) return { in: true, href: '' };
		return {
			in: nav.getAttribute('isloggedin') === 'true',
			href: nav.getAttribute('signinlinkhref') || ''
		};
	}`)
	if err != nil || res.Value.Get("in").Bool() {
		return false
	}
	href := strings.TrimSpace(res.Value.Get("href").Str())
	if href == "" {
		return false
	}
	if strings.HasPrefix(href, "/") {
		href = "https://store.epicgames.com" + href
	}
	emitProgress(opts, store.LogInfo, "Syncing EGS-V2 product page session via Epic SSO...")
	if err := page.Navigate(href); err != nil {
		return false
	}
	_ = page.WaitDOMStable(600*time.Millisecond, 0.2)
	time.Sleep(1500 * time.Millisecond)

	if pageHasCaptchaChallenge(page) {
		return true
	}

	// If Epic shows the one-click "Welcome back" account picker (/id/login/switch-account),
	// click the signed-in account card matching user.
	if info, err := page.Info(); err == nil && strings.Contains(info.URL, "switch-account") {
		_, _ = page.Eval(`(wantUser) => {
			const lower = (wantUser || '').toLowerCase();
			const els = Array.from(document.querySelectorAll('button, a, div[role="button"], li'));
			const card = els.find(e => {
				const t = (e.innerText || '').toLowerCase();
				return lower && t.includes(lower) && !t.includes('another account') && !t.includes('manage accounts');
			});
			if (card) card.click();
		}`, user)
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			if pageHasCaptchaChallenge(page) {
				return true
			}
			if info2, err := page.Info(); err == nil && strings.HasPrefix(info2.URL, "https://store.epicgames.com") {
				_ = page.WaitDOMStable(600*time.Millisecond, 0.2)
				return false
			}
			time.Sleep(400 * time.Millisecond)
		}
	}
	return pageHasCaptchaChallenge(page)
}

// pageHasCaptchaChallenge detects Epic's "One more step" Talon / hCaptcha security check
// overlays on either the top-level page or inside a checkout iframe.
func pageHasCaptchaChallenge(p *rod.Page) bool {
	if p == nil {
		return false
	}
	res, err := p.Eval(`() => {
		const sel = [
			'#h_captcha_challenge_checkout_free_prod iframe',
			'#talon_frame_checkout_free_prod',
			'.h_captcha_challenge iframe',
			'iframe[src*="hcaptcha"]',
			'iframe[src*="talon"]',
			'iframe[title*="hCaptcha" i]',
			'iframe[title*="challenge" i]'
		].join(',');
		if (document.querySelector(sel)) return true;
		const txt = (document.body ? document.body.innerText : '').toLowerCase();
		if (txt.includes('one more step') && txt.includes('security check')) return true;
		if (txt.includes('please complete a security check')) return true;
		return false;
	}`)
	return err == nil && res.Value.Bool()
}

// waitForCheckoutTarget waits after clicking Get for either:
//  1. Epic's "One more step" / hCaptcha security check modal (returns captcha=true immediately)
//  2. A checkout iframe (#webPurchaseContainer iframe, payment/purchase iframe)
//  3. Inline/direct 2026 EGS-V2 checkout containing "Place Order" directly on the page
func waitForCheckoutTarget(ctx context.Context, page *rod.Page, opts store.ClaimOptions, timeout time.Duration) (target *rod.Page, captcha bool, err error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return nil, false, ctx.Err()
		default:
		}

		// Dismiss any pre-checkout dialogs (device warning, duplicate edition, EULA).
		dismissPreCheckoutDialogs(page, opts)

		// 1. Check for Epic security check / hCaptcha modal first!
		if pageHasCaptchaChallenge(page) {
			return nil, true, nil
		}

		// 2. Check for standard or updated checkout iframe.
		for _, sel := range []string{
			"#webPurchaseContainer iframe",
			`iframe[src*="epicgames.com/purchase"]`,
			`iframe[src*="payment"]`,
		} {
			if el, ferr := page.Timeout(300 * time.Millisecond).Element(sel); ferr == nil {
				if f, err2 := el.Frame(); err2 == nil {
					if pageHasCaptchaChallenge(f) {
						return nil, true, nil
					}
					return f, false, nil
				}
			}
		}

		// 3. Check if 2026 EGS-V2 rendered checkout / Place Order directly on the page.
		if pageHasText(page, "place order") || pageHasText(page, "order summary") {
			return page, false, nil
		}

		time.Sleep(450 * time.Millisecond)
	}
	return nil, false, fmt.Errorf("checkout UI did not appear after clicking Get")
}

// HandoffAndVerify opens game in the installed Windows Epic Games Launcher (if
// available and not a login URL) and polls Epic's GraphQL library until claimed,
// or falls back to clean zero-CDP Chrome when the Launcher is not installed.
func (p *Provider) HandoffAndVerify(ctx context.Context, game store.Game, opts store.ClaimOptions) bool {
	targetURL := game.URL
	if targetURL == "" {
		targetURL = StoreFreeURL
	}
	isLoginURL := strings.Contains(strings.ToLower(targetURL), "/login")

	if LauncherInstalled() && !isLoginURL {
		uri := LauncherURI(targetURL)
		emitProgress(opts, store.LogInfo, fmt.Sprintf("Opening '%s' in Epic Games Launcher (%s)...", fallbackName(game.Title, targetURL), uri))
		if err := OpenInLauncher(targetURL); err != nil {
			emitProgress(opts, store.LogWarn, fmt.Sprintf("Could not open Epic Games Launcher (%v); falling back to clean browser...", err))
		} else {
			emitProgress(opts, store.LogInfo, "Click Get -> Place Order in Epic Games Launcher — watching your Epic library automatically...")
			if p.watchOwnedViaLibrary(ctx, game, 2*time.Minute, opts) {
				emitProgress(opts, store.LogOK, fmt.Sprintf("Verified '%s' is now in your Epic library!", fallbackName(game.Title, urlSlugTail(targetURL))))
				return true
			}
			return false
		}
	}

	emitProgress(opts, store.LogInfo, fmt.Sprintf("Opening clean zero-CDP browser for '%s' — complete checkout, then close the window...", fallbackName(game.Title, targetURL)))
	if err := p.browser.OpenNativeBrowser(ctx, targetURL); err == nil {
		if p.verifyOwnedViaLibrary(context.Background(), game, opts) {
			emitProgress(opts, store.LogOK, fmt.Sprintf("Verified '%s' is now in your Epic library!", fallbackName(game.Title, urlSlugTail(targetURL))))
			return true
		}
	}
	return false
}

// watchOwnedViaLibrary opens one lightweight headless Chrome session on /free-games
// and polls Epic's GraphQL Library.libraryItems every 5 seconds until the game is
// owned (typically right after the user clicks Place Order in Epic Games Launcher).
func (p *Provider) watchOwnedViaLibrary(ctx context.Context, game store.Game, maxWait time.Duration, opts store.ClaimOptions) bool {
	wCtx, cancel := context.WithTimeout(ctx, maxWait)
	defer cancel()

	sess, err := p.browser.Open(wCtx, browser.LaunchOptions{
		Headless: true,
		Width:    browser.DefaultViewportWidth,
		Height:   browser.DefaultViewportHeight,
	})
	if err != nil {
		return false
	}
	defer sess.Close()

	page, err := p.openFreeGamesPage(wCtx, sess)
	if err != nil {
		return false
	}

	slug := urlSlugTail(game.URL)
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-wCtx.Done():
			return false
		case <-ticker.C:
			lib, err := FetchLibrary(page)
			if err != nil || lib.Total == 0 {
				continue
			}
			if owned, _ := ResolveOfferOwned(page, lib, game.Title, slug, game.Namespace, game.CatalogItemIDs); owned {
				return true
			}
		}
	}
}

func fallbackName(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

// verifyOwnedViaLibrary opens a quick headless check against Epic GraphQL Library.libraryItems
// after the user completes a manual zero-CDP browser handoff.
func (p *Provider) verifyOwnedViaLibrary(ctx context.Context, game store.Game, opts store.ClaimOptions) bool {
	vCtx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	sess, err := p.browser.Open(vCtx, browser.LaunchOptions{
		Headless: true,
		Width:    browser.DefaultViewportWidth,
		Height:   browser.DefaultViewportHeight,
	})
	if err != nil {
		return false
	}
	defer sess.Close()
	page, err := p.openFreeGamesPage(vCtx, sess)
	if err != nil {
		return false
	}
	lib, err := FetchLibrary(page)
	if err != nil || lib.Total == 0 {
		return false
	}
	owned, _ := ResolveOfferOwned(page, lib, game.Title, urlSlugTail(game.URL), game.Namespace, game.CatalogItemIDs)
	return owned
}

func waitPurchaseCTA(page *rod.Page, timeout time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := page.Eval(`() => {
			// 1. Legacy EGS v1 selector
			const legacy = document.querySelector('button[data-testid="purchase-cta-button"]');
			if (legacy) {
				const t = (legacy.innerText || legacy.textContent || '').trim();
				if (t.length >= 3) return t;
			}
			// 2. 2026 EGS-V2 selector (plain CTA button with Get / In Library / Owned / Requires Base Game)
			const btns = Array.from(document.querySelectorAll('button, a[role="button"]'));
			const match = btns.find(b => {
				const r = b.getBoundingClientRect();
				if (r.width < 60 || r.height < 24) return false;
				const t = (b.innerText || b.textContent || '').trim().toLowerCase();
				return t === 'get' || t === 'in library' || t === 'view in library' || t === 'owned' || t === 'requires base game';
			});
			return match ? (match.innerText || match.textContent || '').trim() : '';
		}`)
		if err == nil {
			txt := strings.TrimSpace(res.Value.Str())
			if len(txt) >= 3 {
				return txt, nil
			}
		}
		time.Sleep(350 * time.Millisecond)
	}
	return "", fmt.Errorf("timeout waiting for purchase CTA button (Get / In Library)")
}

func clickPurchaseCTA(page *rod.Page) error {
	if el, err := page.Timeout(2 * time.Second).Element(`button[data-testid="purchase-cta-button"]`); err == nil {
		return el.Click(proto.InputMouseButtonLeft, 1)
	}
	res, err := page.Eval(`() => {
		const btns = Array.from(document.querySelectorAll('button, a[role="button"]'));
		const match = btns.find(b => {
			const r = b.getBoundingClientRect();
			if (r.width < 60 || r.height < 24) return false;
			const t = (b.innerText || b.textContent || '').trim().toLowerCase();
			return t === 'get';
		});
		if (!match) return false;
		match.click();
		return true;
	}`)
	if err != nil {
		return err
	}
	if !res.Value.Bool() {
		return fmt.Errorf("could not locate Get purchase button on page")
	}
	return nil
}

func extractPageTitleAndBundle(page *rod.Page) (title string, isBundle bool, includes []string) {
	res, err := page.Eval(`() => {
		const isBundle = Array.from(document.querySelectorAll('span')).some(s => (s.textContent || '').trim() === 'About Bundle');
		const h1 = document.querySelector('h1');
		const title = h1 ? (h1.innerText || h1.textContent || '').trim() : '';
		const includes = isBundle
			? Array.from(document.querySelectorAll('.product-card-top-row h5')).map(e => (e.innerText || '').trim()).filter(Boolean)
			: [];
		return { title, isBundle, includes };
	}`)
	if err != nil {
		return "", false, nil
	}
	title = strings.TrimSpace(res.Value.Get("title").Str())
	isBundle = res.Value.Get("isBundle").Bool()
	for _, v := range res.Value.Get("includes").Arr() {
		if s := strings.TrimSpace(v.Str()); s != "" {
			includes = append(includes, s)
		}
	}
	return title, isBundle, includes
}

func dismissPreCheckoutDialogs(page *rod.Page, opts store.ClaimOptions) {
	time.Sleep(800 * time.Millisecond)
	// Device not supported -> Continue
	if pageHasText(page, "device not supported") {
		clickButtonByText(page, "continue")
		time.Sleep(400 * time.Millisecond)
	}
	// Duplicate edition -> Yes, buy now
	if pageHasText(page, "yes, buy now") {
		clickButtonByText(page, "yes, buy now")
		time.Sleep(400 * time.Millisecond)
	}
	// End User License Agreement (one-time per account)
	if pageHasText(page, "end user license agreement") {
		emitProgress(opts, store.LogInfo, "Accepting Epic End User License Agreement...")
		_, _ = page.Eval(`() => {
			const cb = document.querySelector('input#agree, input[type="checkbox"]');
			if (cb && !cb.checked) cb.click();
		}`)
		time.Sleep(250 * time.Millisecond)
		clickButtonByText(page, "accept")
		time.Sleep(600 * time.Millisecond)
	}
}

func waitAndClickPlaceOrder(frame *rod.Page, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := frame.Eval(`() => {
			const btns = Array.from(document.querySelectorAll('button'));
			const target = btns.find(b => {
				const t = (b.innerText || b.textContent || '').trim().toLowerCase();
				if (!t.includes('place order')) return false;
				if (b.disabled) return false;
				if (b.querySelector('.payment-loading--loading')) return false;
				return true;
			});
			if (!target) return false;
			target.click();
			return true;
		}`)
		if err == nil && res.Value.Bool() {
			return nil
		}
		time.Sleep(400 * time.Millisecond)
	}
	return fmt.Errorf("Place Order button did not become ready")
}

func clickButtonByText(p *rod.Page, needle string) bool {
	res, err := p.Eval(`(needle) => {
		const btns = Array.from(document.querySelectorAll('button, li'));
		const target = btns.find(b => {
			const t = (b.innerText || b.textContent || '').trim().toLowerCase();
			return t === needle || (needle.length >= 4 && t.includes(needle));
		});
		if (!target) return false;
		target.click();
		return true;
	}`, strings.ToLower(needle))
	return err == nil && res.Value.Bool()
}

func pageHasText(p *rod.Page, needle string) bool {
	res, err := p.Eval(`(needle) => {
		return document.body && (document.body.innerText || '').toLowerCase().includes(needle);
	}`, strings.ToLower(needle))
	return err == nil && res.Value.Bool()
}

func iframeHasText(f *rod.Page, needle string) bool {
	return pageHasText(f, needle)
}

func urlSlugTail(raw string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if idx := strings.LastIndex(trimmed, "/"); idx >= 0 && idx < len(trimmed)-1 {
		tail := trimmed[idx+1:]
		if q := strings.IndexByte(tail, '?'); q >= 0 {
			tail = tail[:q]
		}
		return tail
	}
	return trimmed
}
