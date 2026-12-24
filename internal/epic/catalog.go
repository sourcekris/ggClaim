package epic

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/sourcekris/ggClaim/internal/store"
)

const (
	// FreeGamesAPIURL is Epic Games Store's public unauthenticated free-games catalog endpoint.
	FreeGamesAPIURL = "https://store-site-backend-static-ipv4.ak.epicgames.com/freeGamesPromotions"
	StoreFreeURL    = "https://store.epicgames.com/en-US/free-games"
	LoginBaseURL    = "https://www.epicgames.com/id/login?lang=en-US&noHostRedirect=true&redirectUrl=" + StoreFreeURL
)

type apiResponse struct {
	Data struct {
		Catalog struct {
			SearchStore struct {
				Elements []apiElement `json:"elements"`
			} `json:"searchStore"`
		} `json:"Catalog"`
	} `json:"data"`
}

type apiElement struct {
	Title     string `json:"title"`
	ID        string `json:"id"`
	Namespace string `json:"namespace"`
	OfferType string `json:"offerType"`
	Items     []struct {
		ID        string `json:"id"`
		Namespace string `json:"namespace"`
	} `json:"items"`
	ProductSlug string `json:"productSlug"`
	URLSlug     string `json:"urlSlug"`
	CustomAttributes []struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	} `json:"customAttributes"`
	CatalogNS struct {
		Mappings []struct {
			PageSlug string `json:"pageSlug"`
			PageType string `json:"pageType"`
		} `json:"mappings"`
	} `json:"catalogNs"`
	OfferMappings []struct {
		PageSlug string `json:"pageSlug"`
		PageType string `json:"pageType"`
	} `json:"offerMappings"`
	Price struct {
		TotalPrice struct {
			DiscountPrice int `json:"discountPrice"`
			OriginalPrice int `json:"originalPrice"`
			FmtPrice      struct {
				OriginalPrice string `json:"originalPrice"`
				DiscountPrice string `json:"discountPrice"`
			} `json:"fmtPrice"`
		} `json:"totalPrice"`
	} `json:"price"`
	Promotions *struct {
		PromotionalOffers         []promoGroup `json:"promotionalOffers"`
		UpcomingPromotionalOffers []promoGroup `json:"upcomingPromotionalOffers"`
	} `json:"promotions"`
}

type promoGroup struct {
	PromotionalOffers []promoOffer `json:"promotionalOffers"`
}

type promoOffer struct {
	StartDate       string `json:"startDate"`
	EndDate         string `json:"endDate"`
	DiscountSetting struct {
		DiscountType       string `json:"discountType"`
		DiscountPercentage int    `json:"discountPercentage"`
	} `json:"discountSetting"`
}

// FetchCatalog queries Epic's public free-games JSON endpoint with pure Go net/http.
func FetchCatalog(ctx context.Context, client *http.Client, region string) ([]store.Game, error) {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	u, _ := url.Parse(FreeGamesAPIURL)
	q := u.Query()
	q.Set("locale", "en-US")
	if region = strings.TrimSpace(strings.ToUpper(region)); region != "" {
		q.Set("country", region)
		q.Set("allowCountries", region)
	}
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch epic catalog: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("epic catalog HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("read epic catalog: %w", err)
	}
	return ParseCatalogJSON(body, time.Now())
}

// ParseCatalogJSON extracts active and upcoming free game offers from Epic's JSON payload.
func ParseCatalogJSON(data []byte, now time.Time) ([]store.Game, error) {
	var parsed apiResponse
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("decode epic catalog json: %w", err)
	}

	var games []store.Game
	for _, el := range parsed.Data.Catalog.SearchStore.Elements {
		if el.Promotions == nil {
			continue
		}

		activeOffer, isActive := findFreePromo(el.Promotions.PromotionalOffers, now, true)
		upcomingOffer, isUpcoming := findFreePromo(el.Promotions.UpcomingPromotionalOffers, now, false)

		if !isActive && !isUpcoming {
			continue
		}

		slug, isBundle := resolveSlug(el)
		gameURL := StoreFreeURL
		if slug != "" {
			if isBundle {
				gameURL = "https://store.epicgames.com/en-US/bundles/" + slug
			} else {
				gameURL = "https://store.epicgames.com/en-US/p/" + slug
			}
		}

		gameID := slug
		if gameID == "" {
			gameID = el.ID
		}

		origPrice := strings.TrimSpace(el.Price.TotalPrice.FmtPrice.OriginalPrice)
		if origPrice == "" || origPrice == "0" {
			if isUpcoming && !isActive && strings.Contains(strings.ToLower(el.Title), "mystery") {
				origPrice = "Mystery"
			} else {
				origPrice = "Free"
			}
		}

		var itemIDs []string
		for _, it := range el.Items {
			if strings.TrimSpace(it.ID) != "" {
				itemIDs = append(itemIDs, strings.TrimSpace(it.ID))
			}
		}

		if isActive {
			start, _ := time.Parse(time.RFC3339, activeOffer.StartDate)
			end, _ := time.Parse(time.RFC3339, activeOffer.EndDate)
			games = append(games, store.Game{
				ID:             gameID,
				Store:          store.StoreEpic,
				Title:          strings.TrimSpace(el.Title),
				URL:            gameURL,
				Namespace:      strings.TrimSpace(el.Namespace),
				CatalogItemIDs: itemIDs,
				OriginalPrice:  origPrice,
				StartTime:      start,
				EndTime:        end,
				Status:         store.StatusAvailable,
				Upcoming:       false,
				IsBundle:       isBundle,
			})
		} else if isUpcoming {
			start, _ := time.Parse(time.RFC3339, upcomingOffer.StartDate)
			end, _ := time.Parse(time.RFC3339, upcomingOffer.EndDate)
			games = append(games, store.Game{
				ID:             gameID,
				Store:          store.StoreEpic,
				Title:          strings.TrimSpace(el.Title),
				URL:            gameURL,
				Namespace:      strings.TrimSpace(el.Namespace),
				CatalogItemIDs: itemIDs,
				OriginalPrice:  origPrice,
				StartTime:      start,
				EndTime:        end,
				Status:         store.StatusUpcoming,
				Upcoming:       true,
				IsBundle:       isBundle,
			})
		}
	}

	// Active freebies first (soonest expiry first), then upcoming (soonest unlock first).
	sort.SliceStable(games, func(i, j int) bool {
		if games[i].Upcoming != games[j].Upcoming {
			return !games[i].Upcoming
		}
		if !games[i].Upcoming {
			return games[i].EndTime.Before(games[j].EndTime)
		}
		return games[i].StartTime.Before(games[j].StartTime)
	})

	return games, nil
}

func findFreePromo(groups []promoGroup, now time.Time, requireActive bool) (promoOffer, bool) {
	for _, g := range groups {
		for _, off := range g.PromotionalOffers {
			if off.DiscountSetting.DiscountPercentage != 0 {
				continue
			}
			start, err1 := time.Parse(time.RFC3339, off.StartDate)
			end, err2 := time.Parse(time.RFC3339, off.EndDate)
			if err1 != nil || err2 != nil {
				continue
			}
			if requireActive {
				if !now.Before(start) && now.Before(end) {
					return off, true
				}
			} else {
				if end.After(now) {
					return off, true
				}
			}
		}
	}
	return promoOffer{}, false
}

func resolveSlug(el apiElement) (slug string, isBundle bool) {
	isBundle = strings.EqualFold(el.OfferType, "BUNDLE")

	clean := func(s string) string {
		s = strings.TrimSpace(s)
		s = strings.TrimSuffix(s, "/home")
		s = strings.Trim(s, "/")
		if s == "" || s == "[]" || strings.EqualFold(s, "free-games") {
			return ""
		}
		return s
	}

	for _, m := range el.OfferMappings {
		if s := clean(m.PageSlug); s != "" {
			if strings.EqualFold(m.PageType, "bundle") {
				isBundle = true
			}
			return s, isBundle
		}
	}
	for _, m := range el.CatalogNS.Mappings {
		if s := clean(m.PageSlug); s != "" {
			if strings.EqualFold(m.PageType, "bundle") {
				isBundle = true
			}
			return s, isBundle
		}
	}
	if s := clean(el.ProductSlug); s != "" {
		return s, isBundle
	}
	for _, attr := range el.CustomAttributes {
		if attr.Key == "com.epicgames.app.productSlug" {
			if s := clean(attr.Value); s != "" {
				return s, isBundle
			}
		}
	}
	// Mystery games have a teaser urlSlug (not a real /p/ store page); avoid broken links.
	if s := clean(el.URLSlug); s != "" && !strings.Contains(strings.ToLower(s), "mystery") {
		return s, isBundle
	}
	return "", isBundle
}
