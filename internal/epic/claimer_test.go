package epic

import (
	"testing"

	"github.com/sourcekris/ggClaim/internal/store"
)

func TestClassifyCTAButtonAndSlugTail(t *testing.T) {
	cases := []struct {
		text string
		want store.GameStatus
	}{
		{"Get", store.StatusAvailable},
		{"GET", store.StatusAvailable},
		{"In Library", store.StatusInLibrary},
		{"IN LIBRARY", store.StatusInLibrary},
		{"View In Library", store.StatusInLibrary},
		{"Owned", store.StatusInLibrary},
		{"Requires Base Game", store.StatusNeedsBaseGame},
	}
	for _, tc := range cases {
		if got := ClassifyCTAButton(tc.text); got != tc.want {
			t.Errorf("ClassifyCTAButton(%q) = %q, want %q", tc.text, got, tc.want)
		}
	}

	if got := urlSlugTail("https://store.epicgames.com/en-US/p/fortune-seller-218103?lang=en"); got != "fortune-seller-218103" {
		t.Errorf("urlSlugTail = %q", got)
	}
}

func TestLibraryOwns(t *testing.T) {
	lib := &Library{
		Total:          2,
		Namespaces:     map[string]bool{"5e9c3550e9fc4680b72f76ed64c63d7d": true},
		CatalogItemIDs: map[string]bool{"fd071ae527df4d478f02b312dad4e10a": true},
	}
	if !lib.Owns("5e9c3550e9fc4680b72f76ed64c63d7d", nil) {
		t.Errorf("expected namespace match")
	}
	if !lib.Owns("other-ns", []string{"fd071ae527df4d478f02b312dad4e10a"}) {
		t.Errorf("expected catalog item ID match")
	}
	if lib.Owns("other-ns", []string{"unowned-id"}) {
		t.Errorf("expected unowned item to return false")
	}
}
