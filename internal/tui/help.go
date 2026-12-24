package tui

import (
	"fmt"
	"strings"
)

type helpRow struct {
	heading string
	key     string
	desc    string
}

func (h Host) renderHelp(b *strings.Builder) {
	title, rows := helpContentForTab(h.tab)
	b.WriteString(styleTitle.Render("Help — "+title) + "  " + styleDim.Render("(press h or Esc to close)") + "\n\n")
	for _, ln := range rows {
		if ln.heading != "" {
			b.WriteString(styleOK.Render("  "+ln.heading) + "\n")
			continue
		}
		if ln.key == "" && ln.desc == "" {
			b.WriteByte('\n')
			continue
		}
		if ln.key == "" {
			b.WriteString(styleMeta.Render("  "+ln.desc) + "\n")
			continue
		}
		b.WriteString(fmt.Sprintf("  %-18s  %s\n",
			styleTitle.Render(fmt.Sprintf("%-18s", ln.key)),
			styleMeta.Render(ln.desc),
		))
	}
}

func helpContentForTab(tab activeTab) (string, []helpRow) {
	switch tab {
	case tabOverview:
		return "Overview & Global Keys", []helpRow{
			{heading: "Navigation"},
			{key: "Tab / Shift+Tab", desc: "Cycle through all sidebar pages"},
			{key: "F1 - F5", desc: "Jump directly to any section from anywhere"},
			{key: "1 - 5 / Enter", desc: "Open a section from the Overview menu"},
			{key: "Esc", desc: "Return to Overview (or cancel an active edit)"},
			{key: "h  or  ?", desc: "Toggle contextual help for the current page"},
			{key: "q  or  Ctrl+C", desc: "Quit TUI (keeps Windows 11 System Tray daemon running)"},
			{},
			{heading: "Quick Actions"},
			{key: "c", desc: "Claim all currently available free games"},
			{key: "r", desc: "Refresh Epic Games & GOG free game catalogs"},
			{key: "m", desc: "Start / hand off to Windows 11 System Tray daemon"},
			{key: "b", desc: "Open visible browser if a captcha/login action is pending"},
		}

	case tabFreeGames:
		return "F1 Free Games", []helpRow{
			{heading: "Controls"},
			{key: "↑ / ↓  (k / j)", desc: "Select a free or upcoming game offer"},
			{key: "s  or  ← / →", desc: "Filter by store: All, Epic Games, or GOG.com"},
			{key: "Enter / Space", desc: "Claim the highlighted game immediately"},
			{key: "a  or  c", desc: "Claim all available free games in the current filter"},
			{key: "d", desc: "Toggle Dry-Run mode (stops before final Place Order)"},
			{key: "v", desc: "Toggle Visible browser window vs. headless"},
			{key: "Click URL", desc: "Copy the selected game's URL to the Windows clipboard"},
			{key: "o", desc: "Open the highlighted game page in your default browser"},
			{key: "r", desc: "Re-fetch current & upcoming free games"},
		}

	case tabAccounts:
		return "F2 Accounts & Sessions", []helpRow{
			{heading: "Controls"},
			{key: "↑ / ↓  or  1 / 2", desc: "Select Epic Games or GOG.com"},
			{key: "l  or  Enter", desc: "Open isolated Chrome/Edge window for interactive login"},
			{key: "v", desc: "Verify saved persistent browser sessions"},
			{key: "e", desc: "Store optional Windows DPAPI encrypted credentials & TOTP"},
			{key: "x", desc: "Delete saved DPAPI credentials for the selected store"},
			{key: "n", desc: "Toggle GOG promotional newsletter auto-unsubscribe"},
			{},
			{desc: "Passwords and TOTP secrets are encrypted with Windows CryptProtectData."},
		}

	case tabHistory:
		return "F3 Claim History", []helpRow{
			{heading: "Controls"},
			{key: "↑ / ↓  (k / j)", desc: "Scroll through historical claim records"},
			{key: "s  or  ← / →", desc: "Filter history by store (All / Epic Games / GOG)"},
			{key: "/", desc: "Search by game title, account, or claim status"},
			{key: "Click URL", desc: "Copy the selected record's URL to the Windows clipboard"},
			{key: "o", desc: "Open the selected record's URL in your default browser"},
			{key: "e", desc: "Export claim history snapshot as JSON"},
		}

	case tabSchedule:
		return "F4 Schedule, Tray & Toasts", []helpRow{
			{heading: "Controls"},
			{key: "↑ / ↓  (k / j)", desc: "Select a scheduler, tray, or notification setting"},
			{key: "← / → / Enter", desc: "Toggle setting or cycle check interval (1h-24h)"},
			{key: "m", desc: "Start or stop the background Windows 11 System Tray app"},
			{key: "p", desc: "Pause or resume scheduled background checks"},
			{key: "t", desc: "Send a test Windows 11 Toast notification"},
		}

	case tabLogs:
		return "F5 Live Activity Log", []helpRow{
			{heading: "Controls"},
			{key: "c", desc: "Clear the in-memory live log display"},
			{key: "s", desc: "Open the failure screenshots folder in Windows Explorer"},
			{key: "r", desc: "Trigger a fresh catalog check"},
		}

	default:
		return "ggClaim", nil
	}
}
