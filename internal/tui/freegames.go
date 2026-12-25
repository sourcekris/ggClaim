package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/sourcekris/ggClaim/internal/store"
)

const freeGamesPageSize = 9

type freeGamesState struct {
	filter      store.StoreID
	cursor      int
	offset      int
	dryRun      bool
	showBrowser bool
}

func newFreeGamesState() freeGamesState {
	return freeGamesState{
		filter: store.StoreAll,
	}
}

func (f *freeGamesState) cycleFilter(delta int) {
	order := []store.StoreID{store.StoreAll, store.StoreEpic, store.StoreGOG}
	cur := 0
	for i, id := range order {
		if id == f.filter {
			cur = i
			break
		}
	}
	f.filter = order[(cur+delta+len(order))%len(order)]
	f.cursor = 0
	f.offset = 0
}

func (f *freeGamesState) clampCursor(n int) {
	if n <= 0 {
		f.cursor = 0
		f.offset = 0
		return
	}
	if f.cursor >= n {
		f.cursor = n - 1
	}
	if f.cursor < 0 {
		f.cursor = 0
	}
	if f.cursor < f.offset {
		f.offset = f.cursor
	}
	if f.cursor >= f.offset+freeGamesPageSize {
		f.offset = f.cursor - freeGamesPageSize + 1
	}
}

func (h Host) filteredGames() []store.Game {
	if h.fg.filter == store.StoreAll || h.fg.filter == "" {
		return h.games
	}
	var out []store.Game
	for _, g := range h.games {
		if g.Store == h.fg.filter {
			out = append(out, g)
		}
	}
	return out
}

func (h Host) updateFreeGamesKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	games := h.filteredGames()
	switch msg.String() {
	case "up", "k":
		if len(games) > 0 {
			if h.fg.cursor > 0 {
				h.fg.cursor--
			} else {
				h.fg.cursor = len(games) - 1
			}
			h.fg.clampCursor(len(games))
		}
		return h, nil

	case "down", "j":
		if len(games) > 0 {
			h.fg.cursor = (h.fg.cursor + 1) % len(games)
			h.fg.clampCursor(len(games))
		}
		return h, nil

	case "s", "right":
		h.fg.cycleFilter(1)
		h.fg.clampCursor(len(h.filteredGames()))
		return h, nil

	case "left":
		h.fg.cycleFilter(-1)
		h.fg.clampCursor(len(h.filteredGames()))
		return h, nil

	case "d":
		h.fg.dryRun = !h.fg.dryRun
		if h.fg.dryRun {
			h.statusLine = "Dry-run enabled (checkout order submission skipped)"
		} else {
			h.statusLine = "Dry-run disabled (live claiming active)"
		}
		return h, nil

	case "v":
		h.fg.showBrowser = !h.fg.showBrowser
		if h.fg.showBrowser {
			h.statusLine = "Visible browser enabled for claiming"
		} else {
			h.statusLine = "Headless browser enabled (opens visible window only if verification is needed)"
		}
		return h, nil

	case "r":
		return h.triggerRefreshGames()

	case "a", "c":
		return h.triggerClaimAll(h.fg.filter)

	case "enter", " ":
		if len(games) == 0 {
			return h, nil
		}
		g := games[h.fg.cursor]
		if g.Upcoming || g.Status == store.StatusUpcoming {
			h.statusLine = fmt.Sprintf("%s unlocks in %s", g.Title, formatCountdown(g.StartTime))
			return h, nil
		}
		if g.Status == store.StatusCaptchaNeeded || g.Status == store.StatusLoginRequired {
			if h.backend != nil {
				b := h.backend
				h.busy = true
				h.busyLabel = fmt.Sprintf("Opened '%s' in Launcher/browser — watching library...", truncateText(g.Title, 28))
				return h, func() tea.Msg {
					ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
					defer cancel()
					if err := b.OpenBrowserForAction(ctx, g.Store, g.URL); err != nil {
						return actionResultMsg{err: err}
					}
					snap, _ := b.Snapshot(ctx)
					return actionResultMsg{snap: &snap, status: fmt.Sprintf("Finished handoff for %s", g.Title)}
				}
			}
		}
		return h.triggerClaimGame(g)

	case "b":
		return h.triggerOpenActionBrowser()

	case "o":
		if len(games) == 0 || h.backend == nil {
			return h, nil
		}
		g := games[h.fg.cursor]
		if g.URL == "" {
			return h, nil
		}
		b := h.backend
		return h, func() tea.Msg {
			if err := b.OpenURL(g.URL); err != nil {
				return actionResultMsg{err: err}
			}
			return actionResultMsg{status: "Opened store page: " + g.Title}
		}
	}
	return h, nil
}

func (h Host) freeGamesChipHits() []hitRect {
	prefix := "Filter [s]: "
	x := lipgloss.Width(prefix)
	filters := []struct {
		id    store.StoreID
		label string
	}{
		{store.StoreAll, "All"},
		{store.StoreEpic, "Epic Games"},
		{store.StoreGOG, "GOG.com"},
	}
	var hits []hitRect
	for i, f := range filters {
		chip := styleChip.Render(f.label)
		if h.fg.filter == f.id {
			chip = styleChipActive.Render(f.label)
		}
		cw := lipgloss.Width(chip)
		hits = append(hits, hitRect{y: 2, x0: x, x1: x + cw, index: i})
		x += cw + 1
	}
	return hits
}

func (h Host) handleFreeGamesMouse(rel tea.MouseMsg) (tea.Model, tea.Cmd) {
	games := h.filteredGames()
	switch rel.Button {
	case tea.MouseButtonWheelUp:
		if h.fg.cursor > 0 {
			h.fg.cursor--
			h.fg.clampCursor(len(games))
		}
		return h, nil
	case tea.MouseButtonWheelDown:
		if h.fg.cursor < len(games)-1 {
			h.fg.cursor++
			h.fg.clampCursor(len(games))
		}
		return h, nil
	}

	if rel.Action != tea.MouseActionPress || rel.Button != tea.MouseButtonLeft {
		return h, nil
	}

	// Row 2: filter chips
	for _, box := range h.freeGamesChipHits() {
		if rel.Y == box.y && rel.X >= box.x0 && rel.X < box.x1 {
			order := []store.StoreID{store.StoreAll, store.StoreEpic, store.StoreGOG}
			h.fg.filter = order[box.index]
			h.fg.cursor = 0
			h.fg.offset = 0
			return h, nil
		}
	}

	// Rows 5..5+visible-1: game list rows
	const listStartY = 5
	visible := min(len(games)-h.fg.offset, freeGamesPageSize)
	if visible < 0 {
		visible = 0
	}
	rowIdx := rel.Y - listStartY
	if rowIdx >= 0 && rowIdx < visible {
		idx := h.fg.offset + rowIdx
		if idx >= 0 && idx < len(games) {
			if h.fg.cursor == idx {
				// Second click on active row claims it (if not upcoming)
				g := games[idx]
				if !g.Upcoming && g.Status != store.StatusUpcoming {
					return h.triggerClaimGame(g)
				}
			}
			h.fg.cursor = idx
		}
		return h, nil
	}

	// Clickable URL row directly below "Selected: ..." (listStartY + visible + 2).
	if len(games) > 0 && rel.Y == listStartY+visible+2 {
		if u := games[h.fg.cursor].URL; u != "" {
			return h.triggerCopyURL(u)
		}
	}
	return h, nil
}

func (h Host) renderFreeGames(b *strings.Builder) {
	avail := h.availableCount()
	badge := styleDim.Render("None Ready")
	if avail > 0 {
		badge = styleOK.Render(fmt.Sprintf("%d Ready to Claim", avail))
	}
	refText := "never"
	if !h.lastRefresh.IsZero() {
		refText = formatRelativeTime(h.lastRefresh)
	}
	b.WriteString(styleTitle.Render("Free Games") + "  " + badge + "    " + styleDim.Render("Updated "+refText) + "\n\n")

	// Row 2: store filter chips + mode flags
	var chips []string
	for _, f := range []struct {
		id    store.StoreID
		label string
	}{
		{store.StoreAll, "All"},
		{store.StoreEpic, "Epic Games"},
		{store.StoreGOG, "GOG.com"},
	} {
		if h.fg.filter == f.id {
			chips = append(chips, styleChipActive.Render(f.label))
		} else {
			chips = append(chips, styleChip.Render(f.label))
		}
	}
	dryChip := styleChip.Render("Dry-Run: Off")
	if h.fg.dryRun {
		dryChip = styleChipWarn.Render("Dry-Run: ON")
	}
	visChip := styleChip.Render("Browser: Headless")
	if h.fg.showBrowser {
		visChip = styleChipActive.Render("Browser: Visible")
	}
	b.WriteString(styleMeta.Render("Filter [s]: ") + strings.Join(chips, " ") + "   " + dryChip + " " + visChip + "\n\n")

	// Row 4: header
	b.WriteString(styleDim.Render(fmt.Sprintf("   %-5s %-34s %-9s %-9s %s", "STORE", "TITLE", "STATUS", "WINDOW", "VALUE")) + "\n")

	games := h.filteredGames()
	if len(games) == 0 {
		b.WriteString("\n  " + styleMeta.Render("No free games found for this filter. Press r to refresh.") + "\n")
		return
	}

	end := min(len(games), h.fg.offset+freeGamesPageSize)
	for i := h.fg.offset; i < end; i++ {
		g := games[i]
		cursor := "  "
		titleStyle := styleMeta
		if i == h.fg.cursor {
			cursor = styleCursor.Render("▸ ")
			titleStyle = styleTitle
		}
		winText := formatCountdown(g.EndTime)
		if g.Upcoming || g.Status == store.StatusUpcoming {
			winText = "in " + formatCountdown(g.StartTime)
		}
		price := g.OriginalPrice
		if price == "" {
			price = "Free"
		}
		title := truncateText(g.Title, 33)
		b.WriteString(fmt.Sprintf(" %s%s  %-34s %s  %-9s %s\n",
			cursor,
			renderStoreTag(g.Store),
			titleStyle.Render(fmt.Sprintf("%-34s", title)),
			renderGameStatusBadge(g.Status),
			styleDim.Render(fmt.Sprintf("%-9s", truncateText(winText, 9))),
			styleDim.Render(truncateText(price, 10)),
		))
	}

	// Selected game detail box
	sel := games[h.fg.cursor]
	b.WriteByte('\n')
	detailLine := fmt.Sprintf("Selected: %s (%s)", sel.Title, sel.Store.DisplayName())
	b.WriteString(styleTitle.Render(truncateText(detailLine, 76)) + "\n")
	if sel.URL != "" {
		b.WriteString(h.renderClickableURL(sel.URL, 62) + "\n")
	}
	if sel.IsBundle && len(sel.BundleIncludes) > 0 {
		b.WriteString(styleMeta.Render("  Bundle: "+truncateText(strings.Join(sel.BundleIncludes, ", "), 67)) + "\n")
	} else if sel.Note != "" {
		b.WriteString(styleMeta.Render("  Note: "+truncateText(sel.Note, 69)) + "\n")
	}
}
