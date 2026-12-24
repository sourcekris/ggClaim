package epic

import (
	"testing"
	"time"

	"github.com/sourcekris/ggClaim/internal/store"
)

func TestParseCatalogJSON(t *testing.T) {
	sample := []byte(`{
  "data": {
    "Catalog": {
      "searchStore": {
        "elements": [
          {
            "title": "Mystery Game 9 - Holiday Sale 2026",
            "id": "mystery-9",
            "offerType": "OTHERS",
            "productSlug": "[]",
            "urlSlug": "holidaysale-mysterygame9-2026",
            "price": { "totalPrice": { "discountPrice": 0, "fmtPrice": { "originalPrice": "0" } } },
            "promotions": {
              "promotionalOffers": [],
              "upcomingPromotionalOffers": [{
                "promotionalOffers": [{
                  "startDate": "2026-12-24T16:00:00.000Z",
                  "endDate": "2026-12-25T16:00:00.000Z",
                  "discountSetting": { "discountType": "PERCENTAGE", "discountPercentage": 0 }
                }]
              }]
            }
          },
          {
            "title": "Fortune Seller",
            "id": "fortune-id",
            "offerType": "OTHERS",
            "productSlug": "fortune-seller-218103",
            "urlSlug": "holidaysale-mysterygame8-2026",
            "price": { "totalPrice": { "discountPrice": 0, "fmtPrice": { "originalPrice": "$14.99" } } },
            "promotions": {
              "promotionalOffers": [{
                "promotionalOffers": [{
                  "startDate": "2026-12-23T16:00:00.000Z",
                  "endDate": "2026-12-24T16:00:00.000Z",
                  "discountSetting": { "discountType": "PERCENTAGE", "discountPercentage": 0 }
                }]
              }],
              "upcomingPromotionalOffers": []
            }
          },
          {
            "title": "Fallout Classic Collection",
            "id": "fallout-bundle",
            "offerType": "BUNDLE",
            "offerMappings": [{ "pageSlug": "fallout-classic-collection", "pageType": "bundle" }],
            "price": { "totalPrice": { "discountPrice": 0, "fmtPrice": { "originalPrice": "$19.99" } } },
            "promotions": {
              "promotionalOffers": [{
                "promotionalOffers": [{
                  "startDate": "2026-12-23T16:00:00.000Z",
                  "endDate": "2026-12-30T16:00:00.000Z",
                  "discountSetting": { "discountType": "PERCENTAGE", "discountPercentage": 0 }
                }]
              }]
            }
          }
        ]
      }
    }
  }
}`)

	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	games, err := ParseCatalogJSON(sample, now)
	if err != nil {
		t.Fatalf("ParseCatalogJSON: %v", err)
	}
	if len(games) != 3 {
		t.Fatalf("got %d games, want 3", len(games))
	}

	// Active offers must be sorted before upcoming, soonest expiry first.
	if games[0].Title != "Fortune Seller" || games[0].Status != store.StatusAvailable {
		t.Fatalf("game[0] = %+v, want active Fortune Seller", games[0])
	}
	if games[0].URL != "https://store.epicgames.com/en-US/p/fortune-seller-218103" {
		t.Errorf("unexpected Fortune Seller URL: %s", games[0].URL)
	}

	if games[1].Title != "Fallout Classic Collection" || !games[1].IsBundle {
		t.Fatalf("game[1] = %+v, want bundle", games[1])
	}
	if games[1].URL != "https://store.epicgames.com/en-US/bundles/fallout-classic-collection" {
		t.Errorf("unexpected bundle URL: %s", games[1].URL)
	}

	if games[2].Title != "Mystery Game 9 - Holiday Sale 2026" || !games[2].Upcoming || games[2].Status != store.StatusUpcoming {
		t.Fatalf("game[2] = %+v, want upcoming mystery game", games[2])
	}
	if games[2].URL != StoreFreeURL {
		t.Errorf("expected mystery placeholder to fall back to StoreFreeURL, got %s", games[2].URL)
	}
	if games[2].OriginalPrice != "Mystery" {
		t.Errorf("expected Mystery price label, got %q", games[2].OriginalPrice)
	}
}
