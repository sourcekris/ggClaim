package gog

import (
	"testing"

	"github.com/sourcekris/ggClaim/internal/store"
)

func TestParseGiveawayHTML(t *testing.T) {
	activeHTML := `<html><body>
<section id="giveaway" class="giveaway">
  <a href="/en/game/the_whispered_world_special_edition">
    <div class="giveaway__content-header">Claim The Whispered World: Special Edition and don't miss the Winter Sale!</div>
  </a>
</section></body></html>`

	games := ParseGiveawayHTML(activeHTML)
	if len(games) != 1 {
		t.Fatalf("got %d giveaways, want 1", len(games))
	}
	if games[0].Title != "The Whispered World: Special Edition" {
		t.Errorf("unexpected title: %q", games[0].Title)
	}
	if games[0].URL != "https://www.gog.com/en/game/the_whispered_world_special_edition" {
		t.Errorf("unexpected URL: %q", games[0].URL)
	}
	if games[0].Status != store.StatusAvailable {
		t.Errorf("unexpected status: %q", games[0].Status)
	}

	claimedHTML := `<div id="giveaway"><div class="giveaway__content-header">Success! Ghostrunner was added to your library</div></div>`
	claimed := ParseGiveawayHTML(claimedHTML)
	if len(claimed) != 1 || claimed[0].Title != "Ghostrunner" || claimed[0].Status != store.StatusInLibrary {
		t.Fatalf("unexpected claimed parse: %+v", claimed)
	}

	noGiveawayHTML := `<html><head><style>.giveaway__image{}</style></head><body><main>No giveaway today</main></body></html>`
	if got := ParseGiveawayHTML(noGiveawayHTML); len(got) != 0 {
		t.Fatalf("expected 0 giveaways when #giveaway absent, got %+v", got)
	}
}
