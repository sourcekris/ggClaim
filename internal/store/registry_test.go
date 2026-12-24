package store_test

import (
	"context"
	"testing"

	"github.com/sourcekris/ggClaim/internal/store"
)

type stubProvider struct {
	id      store.StoreID
	name    string
	aliases []string
}

func (s stubProvider) ID() store.StoreID { return s.id }
func (s stubProvider) Name() string      { return s.name }
func (s stubProvider) Aliases() []string { return s.aliases }
func (s stubProvider) FetchFreeGames(context.Context) ([]store.Game, error) {
	return nil, nil
}
func (s stubProvider) CheckSession(context.Context, store.ClaimOptions) (store.SessionState, error) {
	return store.SessionState{Store: s.id, StoreName: s.name}, nil
}
func (s stubProvider) Login(context.Context, store.ClaimOptions) (store.SessionState, error) {
	return store.SessionState{Store: s.id, StoreName: s.name, LoggedIn: true}, nil
}
func (s stubProvider) ClaimGame(_ context.Context, g store.Game, _ store.ClaimOptions) (store.ClaimResult, error) {
	return store.ClaimResult{Game: g, Status: store.StatusClaimed}, nil
}
func (s stubProvider) ClaimAll(context.Context, store.ClaimOptions) ([]store.ClaimResult, error) {
	return nil, nil
}

func TestRegistryOrderingAndLookup(t *testing.T) {
	store.ResetForTest()
	defer store.ResetForTest()

	store.Register(stubProvider{id: store.StoreGOG, name: "GOG.com", aliases: []string{"gog.com"}})
	store.Register(stubProvider{id: store.StoreEpic, name: "Epic Games", aliases: []string{"egs", "epic-games"}})

	list := store.Providers()
	if len(list) != 2 {
		t.Fatalf("got %d providers, want 2", len(list))
	}
	if list[0].ID() != store.StoreEpic || list[1].ID() != store.StoreGOG {
		t.Fatalf("unexpected ordering: %v, %v", list[0].ID(), list[1].ID())
	}

	if p, ok := store.Lookup("EGS"); !ok || p.ID() != store.StoreEpic {
		t.Fatalf("Lookup(EGS) failed: ok=%v p=%v", ok, p)
	}
	if p, ok := store.Lookup("gog.com"); !ok || p.ID() != store.StoreGOG {
		t.Fatalf("Lookup(gog.com) failed: ok=%v p=%v", ok, p)
	}
	if _, ok := store.Lookup("unknown"); ok {
		t.Fatalf("expected Lookup(unknown) to return false")
	}
}
