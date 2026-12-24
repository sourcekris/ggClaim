package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/sourcekris/ggClaim/internal/store"
)

const maxLogEntries = 14

func (h *Host) recordLog(ev store.LogEvent) {
	h.totalLogs++
	h.logs = append(h.logs, ev)
	if len(h.logs) > maxLogEntries {
		h.logs = h.logs[len(h.logs)-maxLogEntries:]
	}
}

func (h Host) updateLogsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "c":
		h.logs = nil
		h.statusLine = "Live log cleared"
		return h, nil
	case "r":
		return h.triggerRefreshGames()
	case "s":
		if h.backend == nil {
			return h, nil
		}
		b := h.backend
		return h, func() tea.Msg {
			if err := b.OpenScreenshotsDir(); err != nil {
				return actionResultMsg{err: err}
			}
			return actionResultMsg{status: "Opened diagnostic screenshots folder"}
		}
	}
	return h, nil
}

func (h Host) renderLogs(b *strings.Builder) {
	badge := styleDim.Render("Standalone")
	if h.daemon.Running {
		badge = styleOK.Render("Synced w/ Tray")
	}
	b.WriteString(styleTitle.Render("Live Activity Log") + "  " + badge + "    " +
		styleMeta.Render(fmt.Sprintf("Events: %d", h.totalLogs)) + "\n\n")

	if len(h.logs) == 0 {
		b.WriteString(styleMeta.Render("  Waiting for store discovery, login, or claim events...") + "\n\n")
		b.WriteString(styleTitle.Render("  Quick Actions:") + "\n")
		b.WriteString(styleDim.Render("    r  Refresh free games        F1  Browse & claim games") + "\n")
		b.WriteString(styleDim.Render("    s  Open screenshots folder   F2  Manage accounts & login") + "\n")
		return
	}

	for _, ev := range h.logs {
		ts := styleDim.Render(ev.Timestamp.Format("15:04:05"))
		var lvl string
		switch ev.Level {
		case store.LogOK:
			lvl = styleOK.Render("OK  ")
		case store.LogWarn:
			lvl = styleWarn.Render("WARN")
		case store.LogError:
			lvl = styleErr.Render("ERR ")
		default:
			lvl = styleAccent.Render("INFO")
		}
		stTag := styleDim.Render("SYS ")
		if ev.Store != "" {
			stTag = renderStoreTag(ev.Store)
		}
		b.WriteString(fmt.Sprintf("  %s  %s  %s  %s\n",
			ts,
			lvl,
			stTag,
			styleMeta.Render(truncateText(ev.Message, 54)),
		))
	}
}
