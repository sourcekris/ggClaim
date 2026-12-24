// Package store defines the storefront plugin architecture for ggClaim,
// mirroring ggez's modular registry design.
package store

import (
	"sort"
	"strings"
	"sync"
)

var (
	regMu     sync.RWMutex
	providers []Provider
)

// Register adds a storefront provider to the global registry.
// Duplicate store IDs replace the earlier entry so tests stay isolated.
func Register(p Provider) {
	if p == nil {
		return
	}
	regMu.Lock()
	defer regMu.Unlock()
	for i, existing := range providers {
		if existing.ID() == p.ID() {
			providers[i] = p
			return
		}
	}
	providers = append(providers, p)
}

// Providers returns a deterministically ordered snapshot of all registered storefronts
// (Epic Games first, GOG second, then alphabetically by ID).
func Providers() []Provider {
	regMu.RLock()
	defer regMu.RUnlock()
	out := make([]Provider, len(providers))
	copy(out, providers)
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := storeOrder(out[i].ID()), storeOrder(out[j].ID())
		if ri != rj {
			return ri < rj
		}
		return out[i].ID() < out[j].ID()
	})
	return out
}

func storeOrder(id StoreID) int {
	switch id {
	case StoreEpic:
		return 0
	case StoreGOG:
		return 1
	default:
		return 2
	}
}

// Lookup finds a registered storefront by ID or CLI alias (case-insensitive).
func Lookup(name string) (Provider, bool) {
	want := strings.ToLower(strings.TrimSpace(name))
	if want == "" {
		return nil, false
	}
	regMu.RLock()
	defer regMu.RUnlock()
	for _, p := range providers {
		if strings.ToLower(string(p.ID())) == want {
			return p, true
		}
		for _, a := range p.Aliases() {
			if strings.ToLower(a) == want {
				return p, true
			}
		}
	}
	return nil, false
}

// ResetForTest clears registered providers (intended only for unit tests).
func ResetForTest() {
	regMu.Lock()
	defer regMu.Unlock()
	providers = nil
}
