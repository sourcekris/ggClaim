package gog

import (
	"context"
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/sourcekris/ggClaim/internal/store"
)

const (
	StoreHomeURL         = "https://www.gog.com/en"
	GiveawayClaimURL     = "https://www.gog.com/giveaway/claim"
	SubscriptionsURL     = "https://www.gog.com/en/account/settings/subscriptions"
	CookieConsentValue   = `{stamp:%274oR8MJL+bxVlG6g+kl2we5+suMJ+Tv7I4C5d4k+YY4vrnhCD+P23RQ==%27%2Cnecessary:true%2Cpreferences:true%2Cstatistics:true%2Cmarketing:true%2Cmethod:%27explicit%27%2Cver:1%2Cutc:1672331618201%2Cregion:%27en%27}`
)

var (
	reGiveawayBlock  = regexp.MustCompile(`(?is)<[^>]+id=["']giveaway["'][^>]*>.*?</(?:section|div|giveaway-banner)>`)
	reGiveawayHeader = regexp.MustCompile(`(?is)Claim\s+(.*?)\s+and\s+don['’]t\s+miss\s+the|Success!\s+(.*?)\s+was\s+added\s+to`)
	reGiveawayHref   = regexp.MustCompile(`(?is)href=["']((?:https://www\.gog\.com)?/(?:en/)?game/[^"'#?]+)["']`)
	reHTMLTags       = regexp.MustCompile(`<[^>]+>`)
	reGiveawaySlug   = regexp.MustCompile(`[^a-z0-9]+`)
)

// FetchGiveaway checks https://www.gog.com/en for an active giveaway banner.
// Returns an empty slice (no error) when GOG has no live giveaway.
func FetchGiveaway(ctx context.Context, client *http.Client) ([]store.Game, error) {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, StoreHomeURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch gog homepage: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("gog homepage HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("read gog homepage: %w", err)
	}
	return ParseGiveawayHTML(string(body)), nil
}

// ParseGiveawayHTML extracts a GOG giveaway offer from homepage HTML, mirroring
// vogler/free-games-claimer/gog.js (#giveaway + .giveaway__content-header).
func ParseGiveawayHTML(pageHTML string) []store.Game {
	idx := strings.Index(strings.ToLower(pageHTML), `id="giveaway"`)
	if idx < 0 {
		idx = strings.Index(strings.ToLower(pageHTML), `id='giveaway'`)
	}
	if idx < 0 {
		return nil
	}

	// Inspect a bounded slice starting at id="giveaway".
	start := max(0, idx-64)
	end := min(len(pageHTML), idx+8192)
	snippet := pageHTML[start:end]
	if block := reGiveawayBlock.FindString(snippet); block != "" {
		snippet = block
	}

	plain := html.UnescapeString(reHTMLTags.ReplaceAllString(snippet, " "))
	plain = strings.Join(strings.Fields(plain), " ")

	title, claimed := ParseGiveawayHeader(plain)
	if title == "" {
		return nil
	}

	gameURL := StoreHomeURL
	if m := reGiveawayHref.FindStringSubmatch(snippet); len(m) > 1 {
		href := m[1]
		if strings.HasPrefix(href, "/") {
			gameURL = "https://www.gog.com" + href
		} else {
			gameURL = href
		}
	}

	status := store.StatusAvailable
	if claimed {
		status = store.StatusInLibrary
	}
	return []store.Game{
		{
			ID:            SlugifyTitle(title),
			Store:         store.StoreGOG,
			Title:         title,
			URL:           gameURL,
			OriginalPrice: "Giveaway",
			Status:        status,
		},
	}
}

// ParseGiveawayHeader extracts the giveaway title and whether the banner already
// indicates "Success! <title> was added to your library".
func ParseGiveawayHeader(text string) (title string, alreadyAdded bool) {
	m := reGiveawayHeader.FindStringSubmatch(text)
	if len(m) < 3 {
		return "", false
	}
	if t := strings.TrimSpace(m[1]); t != "" {
		return t, false
	}
	if t := strings.TrimSpace(m[2]); t != "" {
		return t, true
	}
	return "", false
}

// SlugifyTitle produces a stable lowercase ID from a game title.
func SlugifyTitle(title string) string {
	s := strings.ToLower(strings.TrimSpace(title))
	s = reGiveawaySlug.ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}
