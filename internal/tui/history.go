package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/sourcekris/ggClaim/internal/store"
)

const historyPageSize = 10

type historyState struct {
	filter    store.StoreID
	query     string
	searching bool
	cursor    int
	offset    int
}

func newHistoryState() historyState {
	return historyState{filter: store.StoreAll}
}

func (hs *historyState) cycleFilter(delta int) {
	order := []store.StoreID{store.StoreAll, store.StoreEpic, store.StoreGOG}
	cur := 0
	for i, id := range order {
		if id == hs.filter {
			cur = i
			break
		}
	}
	hs.filter = order[(cur+delta+len(order))%len(order)]
	hs.cursor = 0
	hs.offset = 0
}

func (hs *historyState) clampCursor(n int) {
	if n <= 0 {
		hs.cursor = 0
		hs.offset = 0
		return
	}
	if hs.cursor >= n {
		hs.cursor = n - 1
	}
	if hs.cursor < 0 {
		hs.cursor = 0
	}
	if hs.cursor < hs.offset {
		hs.offset = hs.cursor
	}
	if hs.cursor >= hs.offset+historyPageSize {
		hs.offset = hs.cursor - historyPageSize + 1
	}
}

func (h Host) filteredHistory() []store.ClaimRecord {
	q := strings.ToLower(strings.TrimSpace(h.hist.query))
	var out []store.ClaimRecord
	for _, rec := range h.history {
		if h.hist.filter != store.StoreAll && h.hist.filter != "" && rec.Store != h.hist.filter {
			continue
		}
		if q != "" &&
			!strings.Contains(strings.ToLower(rec.Title), q) &&
			!strings.Contains(strings.ToLower(string(rec.Status)), q) &&
			!strings.Contains(strings.ToLower(rec.Account), q) {
			continue
		}
		out = append(out, rec)
	}
	return out
}

func (h Host) updateHistoryKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	recs := h.filteredHistory()
	switch msg.String() {
	case "up", "k":
		if len(recs) > 0 {
			if h.hist.cursor > 0 {
				h.hist.cursor--
			} else {
				h.hist.cursor = len(recs) - 1
			}
			h.hist.clampCursor(len(recs))
		}
		return h, nil
	case "down", "j":
		if len(recs) > 0 {
			h.hist.cursor = (h.hist.cursor + 1) % len(recs)
			h.hist.clampCursor(len(recs))
		}
		return h, nil
	case "s", "right":
		h.hist.cycleFilter(1)
		h.hist.clampCursor(len(h.filteredHistory()))
		return h, nil
	case "left":
		h.hist.cycleFilter(-1)
		h.hist.clampCursor(len(h.filteredHistory()))
		return h, nil
	case "/":
		h.hist.searching = true
		h.statusLine = "Filtering history (Enter to apply, Esc to clear)"
		return h, nil
	case "o":
		if len(recs) == 0 || h.backend == nil {
			return h, nil
		}
		rec := recs[h.hist.cursor]
		if rec.URL == "" {
			return h, nil
		}
		b := h.backend
		return h, func() tea.Msg {
			if err := b.OpenURL(rec.URL); err != nil {
				return actionResultMsg{err: err}
			}
			return actionResultMsg{status: "Opened store page: " + rec.Title}
		}
	case "e":
		if h.backend == nil {
			return h, nil
		}
		b := h.backend
		return h, func() tea.Msg {
			path, err := b.ExportHistory()
			if err != nil {
				return actionResultMsg{err: fmt.Errorf("export history: %w", err)}
			}
			return actionResultMsg{status: "Exported claim history to " + path}
		}
	}
	return h, nil
}

func (h Host) handleHistorySearchKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		h.hist.searching = false
		h.hist.query = ""
		h.hist.clampCursor(len(h.filteredHistory()))
		h.statusLine = "History search cleared"
		return h, nil
	case tea.KeyEnter:
		h.hist.searching = false
		h.hist.clampCursor(len(h.filteredHistory()))
		h.statusLine = fmt.Sprintf("Matched %d history record(s)", len(h.filteredHistory()))
		return h, nil
	case tea.KeyBackspace:
		r := []rune(h.hist.query)
		if len(r) > 0 {
			h.hist.query = string(r[:len(r)-1])
		}
		h.hist.clampCursor(len(h.filteredHistory()))
		return h, nil
	case tea.KeySpace:
		if len([]rune(h.hist.query)) < 40 {
			h.hist.query += " "
		}
		h.hist.clampCursor(len(h.filteredHistory()))
		return h, nil
	case tea.KeyRunes:
		for _, r := range msg.Runes {
			if r >= 0x20 && r <= 0x7E && len([]rune(h.hist.query)) < 40 {
				h.hist.query += string(r)
			}
		}
		h.hist.clampCursor(len(h.filteredHistory()))
		return h, nil
	}
	return h, nil
}

func (h Host) handleHistoryMouse(rel tea.MouseMsg) (tea.Model, tea.Cmd) {
	recs := h.filteredHistory()
	switch rel.Button {
	case tea.MouseButtonWheelUp:
		if h.hist.cursor > 0 {
			h.hist.cursor--
			h.hist.clampCursor(len(recs))
		}
	case tea.MouseButtonWheelDown:
		if h.hist.cursor < len(recs)-1 {
			h.hist.cursor++
			h.hist.clampCursor(len(recs))
		}
	case tea.MouseButtonLeft:
		if rel.Action == tea.MouseActionPress {
			const listStartY = 5
			visible := min(len(recs)-h.hist.offset, historyPageSize)
			if visible < 0 {
				visible = 0
			}
			rowIdx := rel.Y - listStartY
			if rowIdx >= 0 && rowIdx < visible {
				idx := h.hist.offset + rowIdx
				if idx >= 0 && idx < len(recs) {
					h.hist.cursor = idx
				}
				return h, nil
			}
			// Clickable URL row below the table (listStartY + visible + 1).
			if len(recs) > 0 && rel.Y == listStartY+visible+1 {
				if u := recs[h.hist.cursor].URL; u != "" {
					return h.triggerCopyURL(u)
				}
			}
		}
	}
	return h, nil
}

func (h Host) renderHistory(b *strings.Builder) {
	b.WriteString(styleTitle.Render("Claim History") + "  " +
		styleOK.Render(fmt.Sprintf("%d Claimed", h.claimedCount())) + "  " +
		styleDim.Render(fmt.Sprintf("(%d total records)", len(h.history))) + "\n\n")

	var chips []string
	for _, f := range []struct {
		id    store.StoreID
		label string
	}{
		{store.StoreAll, "All"},
		{store.StoreEpic, "Epic Games"},
		{store.StoreGOG, "GOG.com"},
	} {
		if h.hist.filter == f.id {
			chips = append(chips, styleChipActive.Render(f.label))
		} else {
			chips = append(chips, styleChip.Render(f.label))
		}
	}
	searchText := styleDim.Render("press / to search")
	if h.hist.searching {
		searchText = styleEditBox.Render(h.hist.query + "█")
	} else if h.hist.query != "" {
		searchText = styleAccent.Render("/" + h.hist.query)
	}
	b.WriteString(styleMeta.Render("Store [s]: ") + strings.Join(chips, " ") + "   " + styleMeta.Render("Search: ") + searchText + "\n\n")

	b.WriteString(styleDim.Render(fmt.Sprintf("   %-12s %-5s %-34s %-9s %s", "DATE", "STORE", "TITLE", "STATUS", "ACCOUNT")) + "\n")

	recs := h.filteredHistory()
	if len(recs) == 0 {
		b.WriteString("\n  " + styleMeta.Render("No claim history records match the current filter.") + "\n")
		return
	}

	end := min(len(recs), h.hist.offset+historyPageSize)
	for i := h.hist.offset; i < end; i++ {
		rec := recs[i]
		cursor := "  "
		titleStyle := styleMeta
		if i == h.hist.cursor {
			cursor = styleCursor.Render("▸ ")
			titleStyle = styleTitle
		}
		when := rec.ClaimedAt
		if when.IsZero() {
			when = rec.UpdatedAt
		}
		dateStr := "—"
		if !when.IsZero() {
			dateStr = when.Format("2006-01-02")
		}
		b.WriteString(fmt.Sprintf(" %s%-12s %s  %-34s %s  %s\n",
			cursor,
			styleDim.Render(dateStr),
			renderStoreTag(rec.Store),
			titleStyle.Render(fmt.Sprintf("%-34s", truncateText(rec.Title, 33))),
			renderGameStatusBadge(rec.Status),
			styleDim.Render(truncateText(fallbackText(rec.Account, "—"), 14)),
		))
	}

	if sel := recs[h.hist.cursor]; sel.URL != "" {
		b.WriteByte('\n')
		b.WriteString(h.renderClickableURL(sel.URL, 62) + "\n")
	}
}
