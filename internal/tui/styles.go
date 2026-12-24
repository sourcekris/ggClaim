package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/sourcekris/ggClaim/internal/store"
)

// Exact ggez visual palette & LipGloss styling tokens.
const (
	sidebarInnerW = 28 // inner text width inside padding
	sidebarWidth  = 30 // Width(30) includes Padding(0, 1) -> 28 inner cols
	sidebarOuterW = 32 // 30 + 2 rounded border cols
	mainCardX     = 33 // sidebarOuterW + 1 spacer col
	mainContentX  = 36 // mainCardX + 1 border + 2 left padding
	mainContentY  = 1  // 1 top border
)

// 3-line block ASCII logo (28 cols exact) mirroring ggez's exact GG glyph style.
const (
	logoLine1 = "█▀▀▀ █▀▀▀ █▀▀ █  ▄▀█ █ █▀▄▀█"
	logoLine2 = "█ ▀█ █ ▀█ █   █  █▀█ █ █ ▀ █"
	logoLine3 = "▀▀▀▀ ▀▀▀▀ ▀▀▀ ▀▀ ▀ ▀ ▀ ▀   ▀"
)

var (
	styleSidebar = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#374151")).
			Padding(0, 1).
			Width(sidebarWidth)

	styleBox = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#4B5563")).
			Padding(0, 2)

	styleLogoTop = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FB923C"))

	styleLogoMid = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#F97316"))

	styleLogoBot = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#EA580C"))

	styleTitle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#F9FAFB"))

	styleMeta = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#9CA3AF"))

	styleTabActive = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#111827")).
			Background(lipgloss.Color("#38BDF8")).
			Width(sidebarInnerW).
			Padding(0, 1)

	styleTabInactive = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#D1D5DB")).
				Width(sidebarInnerW).
				Padding(0, 1)

	styleDim = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#6B7280"))

	styleAccent = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#38BDF8"))

	styleOK = lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("#34D399"))

	styleWarn = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FBBF24"))

	styleErr = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#F87171"))

	styleStatusOK = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#93C5FD"))

	styleStatusErr = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#F87171"))

	styleChipActive = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#111827")).
			Background(lipgloss.Color("#34D399")).
			Padding(0, 1)

	styleChipWarn = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#111827")).
			Background(lipgloss.Color("#FBBF24")).
			Padding(0, 1)

	styleChip = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#D1D5DB")).
			Background(lipgloss.Color("#1F2937")).
			Padding(0, 1)

	styleEditBox = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#F9FAFB")).
			Background(lipgloss.Color("#1E3A8A")).
			Padding(0, 1)

	styleCursor = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#38BDF8"))

	styleURL = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#38BDF8")).
			Underline(true)

	styleURLFlash = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#34D399")).
			Underline(true)
)

func truncateText(s string, maxChars int) string {
	if maxChars < 4 {
		return s
	}
	r := []rune(s)
	if len(r) <= maxChars {
		return s
	}
	return string(r[:maxChars-3]) + "..."
}

func renderStoreTag(id store.StoreID) string {
	switch id {
	case store.StoreEpic:
		return styleAccent.Render("EPIC")
	case store.StoreGOG:
		return lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#C084FC")).Render("GOG ")
	default:
		return styleDim.Render("----")
	}
}

func renderGameStatusBadge(st store.GameStatus) string {
	switch st {
	case store.StatusAvailable:
		return styleOK.Render("FREE NOW")
	case store.StatusClaimed, store.StatusManual:
		return styleOK.Render("CLAIMED ")
	case store.StatusInLibrary:
		return styleStatusOK.Render("OWNED   ")
	case store.StatusUpcoming:
		return styleWarn.Render("UPCOMING")
	case store.StatusCaptchaNeeded:
		return styleWarn.Render("CAPTCHA ")
	case store.StatusLoginRequired:
		return styleWarn.Render("SIGN IN ")
	case store.StatusSkipped:
		return styleDim.Render("DRY RUN ")
	case store.StatusEnded:
		return styleDim.Render("ENDED   ")
	case store.StatusUnavailable:
		return styleErr.Render("REGION  ")
	case store.StatusNeedsBaseGame:
		return styleWarn.Render("BASE REQ")
	case store.StatusFailed:
		return styleErr.Render("FAILED  ")
	default:
		return styleDim.Render(truncateText(strings.ToUpper(string(st)), 8))
	}
}

func formatCountdown(target time.Time) string {
	if target.IsZero() {
		return "—"
	}
	d := time.Until(target)
	if d <= 0 {
		return "ended"
	}
	days := int(d.Hours()) / 24
	hours := int(d.Hours()) % 24
	mins := int(d.Minutes()) % 60
	if days > 0 {
		return fmt.Sprintf("%dd %dh", days, hours)
	}
	if hours > 0 {
		return fmt.Sprintf("%dh %dm", hours, mins)
	}
	return fmt.Sprintf("%dm", max(mins, 1))
}

func formatRelativeTime(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := time.Since(t)
	if d < 0 {
		return "in " + formatCountdown(t)
	}
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return t.Format("Jan 02")
	}
}
