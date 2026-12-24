package epic

import (
	"fmt"
	"strings"

	"github.com/go-rod/rod"
)

// Library holds a snapshot of the signed-in user's owned Epic Games library
// fetched via store.epicgames.com/graphql (Library.libraryItems).
type Library struct {
	Total           int
	Namespaces      map[string]bool
	CatalogItemIDs  map[string]bool
}

// Owns reports whether the library contains any matching namespace or catalog item ID.
func (l *Library) Owns(namespace string, itemIDs []string) bool {
	if l == nil {
		return false
	}
	if ns := strings.TrimSpace(namespace); ns != "" && l.Namespaces[ns] {
		return true
	}
	for _, id := range itemIDs {
		if id = strings.TrimSpace(id); id != "" && l.CatalogItemIDs[id] {
			return true
		}
	}
	return false
}

// FetchLibrary queries Epic's same-origin GraphQL endpoint for all items in the
// signed-in user's library (paginating via responseMetadata.nextCursor).
func FetchLibrary(page *rod.Page) (*Library, error) {
	res, err := page.Eval(`async () => {
		const gql = async (query, variables) => {
			const r = await fetch('https://store.epicgames.com/graphql', {
				method: 'POST',
				credentials: 'include',
				headers: { 'content-type': 'application/json' },
				body: JSON.stringify({ query, variables })
			});
			if (!r.ok) throw new Error('HTTP ' + r.status);
			return r.json();
		};

		const namespaces = {};
		const items = {};
		let total = 0;
		let cursor = null;

		for (let p = 0; p < 30; p++) {
			const data = await gql(
				'query($c: String) { Library { libraryItems(cursor: $c) { records { namespace catalogItemId } responseMetadata { nextCursor } } } }',
				{ c: cursor }
			);
			const li = data && data.data && data.data.Library && data.data.Library.libraryItems;
			if (!li || !Array.isArray(li.records)) break;
			for (const rec of li.records) {
				total++;
				if (rec.namespace) namespaces[rec.namespace] = true;
				if (rec.catalogItemId) items[rec.catalogItemId] = true;
			}
			cursor = li.responseMetadata && li.responseMetadata.nextCursor ? li.responseMetadata.nextCursor : null;
			if (!cursor) break;
		}
		return { total, namespaces: Object.keys(namespaces), items: Object.keys(items) };
	}`)
	if err != nil {
		return nil, fmt.Errorf("fetch Epic library via GraphQL: %w", err)
	}

	lib := &Library{
		Total:          res.Value.Get("total").Int(),
		Namespaces:     make(map[string]bool),
		CatalogItemIDs: make(map[string]bool),
	}
	for _, v := range res.Value.Get("namespaces").Arr() {
		if s := strings.TrimSpace(v.Str()); s != "" {
			lib.Namespaces[s] = true
		}
	}
	for _, v := range res.Value.Get("items").Arr() {
		if s := strings.TrimSpace(v.Str()); s != "" {
			lib.CatalogItemIDs[s] = true
		}
	}
	return lib, nil
}

// ResolveOfferOwned checks whether a free offer (by title, slug, and optional
// catalog namespace/item IDs) is already owned in lib. When freeGamesPromotions
// wraps a Holiday Mystery Game under a vault namespace, it resolves the game's
// real namespace & item IDs via Catalog.searchStore.
func ResolveOfferOwned(page *rod.Page, lib *Library, title, slug, namespace string, itemIDs []string) (owned bool, resolvedTitle string) {
	if lib == nil || lib.Total == 0 {
		return false, title
	}
	// Fast path: direct namespace/item match from catalog metadata (skip generic vault namespace).
	const mysteryVaultNS = "d5241c76f178492ea1540fce45616757"
	if namespace != "" && namespace != mysteryVaultNS && lib.Owns(namespace, itemIDs) {
		return true, title
	}

	// Resolve real store namespace/item IDs via Catalog.searchStore using title or slug.
	queryTerm := strings.TrimSpace(title)
	if queryTerm == "" {
		queryTerm = strings.ReplaceAll(strings.TrimSpace(slug), "-", " ")
	}
	if queryTerm == "" {
		return false, title
	}

	res, err := page.Eval(`async (kw, wantSlug) => {
		const r = await fetch('https://store.epicgames.com/graphql', {
			method: 'POST',
			credentials: 'include',
			headers: { 'content-type': 'application/json' },
			body: JSON.stringify({
				query: 'query($kw: String!) { Catalog { searchStore(locale: "en-US", keywords: $kw, count: 10) { elements { id namespace title productSlug urlSlug catalogNs { mappings { pageSlug } } offerMappings { pageSlug } items { id namespace } } } } }',
				variables: { kw }
			})
		});
		if (!r.ok) return null;
		const d = await r.json();
		const els = d && d.data && d.data.Catalog && d.data.Catalog.searchStore && d.data.Catalog.searchStore.elements;
		if (!Array.isArray(els) || els.length === 0) return null;

		const norm = s => (s || '').toLowerCase().replace(/[^a-z0-9]+/g, ' ').trim();
		const targetTitle = norm(kw);
		const targetSlug = (wantSlug || '').toLowerCase().trim();

		// Prefer exact slug match, then exact title match.
		let best = null;
		for (const el of els) {
			const slugs = [
				el.productSlug,
				el.urlSlug,
				...((el.offerMappings || []).map(m => m.pageSlug)),
				...((el.catalogNs && el.catalogNs.mappings ? el.catalogNs.mappings : []).map(m => m.pageSlug))
			].filter(Boolean).map(s => s.toLowerCase());
			if (targetSlug && slugs.some(s => s === targetSlug || s.startsWith(targetSlug))) {
				best = el;
				break;
			}
			if (!best && norm(el.title) === targetTitle) {
				best = el;
			}
		}
		if (!best) return null;
		return {
			title: best.title || '',
			namespace: best.namespace || '',
			items: (best.items || []).map(i => i.id).filter(Boolean)
		};
	}`, queryTerm, slug)
	if err != nil || res.Value.Nil() {
		return false, title
	}

	realNS := strings.TrimSpace(res.Value.Get("namespace").Str())
	realTitle := strings.TrimSpace(res.Value.Get("title").Str())
	var realItems []string
	for _, v := range res.Value.Get("items").Arr() {
		if s := strings.TrimSpace(v.Str()); s != "" {
			realItems = append(realItems, s)
		}
	}
	if realTitle == "" {
		realTitle = title
	}
	if realNS != "" && realNS != mysteryVaultNS && lib.Owns(realNS, realItems) {
		return true, realTitle
	}
	return false, realTitle
}
