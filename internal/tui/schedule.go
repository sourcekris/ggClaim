package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

type scheduleRow int

const (
	schedRowEnabled scheduleRow = iota
	schedRowInterval
	schedRowAutostart
	schedRowToasts
	schedRowAutoOpenCaptcha
	schedRowHeadless
	schedRowCount
)

var validIntervals = []int{1, 3, 6, 12, 24}

type scheduleState struct {
	cursor scheduleRow
}

func newScheduleState() scheduleState {
	return scheduleState{}
}

func (h Host) updateScheduleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		if h.sched.cursor > 0 {
			h.sched.cursor--
		} else {
			h.sched.cursor = schedRowCount - 1
		}
		return h, nil

	case "down", "j":
		h.sched.cursor = (h.sched.cursor + 1) % schedRowCount
		return h, nil

	case "left":
		return h.adjustScheduleRow(-1)

	case "right", "enter", " ":
		return h.adjustScheduleRow(1)

	case "p":
		if h.backend == nil {
			return h, nil
		}
		b := h.backend
		return h, func() tea.Msg {
			st, err := b.ToggleDaemonPause()
			if err != nil {
				return actionResultMsg{err: err}
			}
			label := "Scheduler resumed"
			if st.Paused {
				label = "Scheduler paused"
			}
			return actionResultMsg{daemon: &st, status: label}
		}

	case "m":
		if h.backend == nil || h.busy {
			return h, nil
		}
		b := h.backend
		if h.daemon.Running {
			return h, func() tea.Msg {
				st, err := b.StopTrayDaemon()
				if err != nil {
					return actionResultMsg{err: err}
				}
				return actionResultMsg{daemon: &st, status: "Stopped Windows 11 System Tray daemon"}
			}
		}
		return h, func() tea.Msg {
			st, err := b.StartTrayDaemon()
			if err != nil {
				return actionResultMsg{err: err}
			}
			return actionResultMsg{daemon: &st, status: "Started Windows 11 System Tray daemon"}
		}

	case "t":
		if h.backend == nil {
			return h, nil
		}
		b := h.backend
		return h, func() tea.Msg {
			if err := b.TestToast(); err != nil {
				return actionResultMsg{err: fmt.Errorf("test toast: %w", err)}
			}
			return actionResultMsg{status: "Sent Windows 11 test toast notification"}
		}
	}
	return h, nil
}

func (h Host) adjustScheduleRow(delta int) (tea.Model, tea.Cmd) {
	cfg := h.schedule
	if cfg.IntervalHours <= 0 {
		cfg.IntervalHours = 6
	}
	var desc string
	switch h.sched.cursor {
	case schedRowEnabled:
		cfg.Enabled = !cfg.Enabled
		desc = fmt.Sprintf("Background auto-claim scheduler: %s", onOff(cfg.Enabled))
	case schedRowInterval:
		idx := 2
		for i, v := range validIntervals {
			if v == cfg.IntervalHours {
				idx = i
				break
			}
		}
		idx = (idx + delta + len(validIntervals)) % len(validIntervals)
		cfg.IntervalHours = validIntervals[idx]
		desc = fmt.Sprintf("Check interval set to every %d hour(s)", cfg.IntervalHours)
	case schedRowAutostart:
		cfg.StartWithWindows = !cfg.StartWithWindows
		desc = fmt.Sprintf("Start tray app with Windows 11: %s", onOff(cfg.StartWithWindows))
	case schedRowToasts:
		cfg.ToastNotifications = !cfg.ToastNotifications
		desc = fmt.Sprintf("Windows 11 Toast notifications: %s", onOff(cfg.ToastNotifications))
	case schedRowAutoOpenCaptcha:
		cfg.AutoOpenOnCaptcha = !cfg.AutoOpenOnCaptcha
		desc = fmt.Sprintf("Auto-open visible browser on CAPTCHA/login: %s", onOff(cfg.AutoOpenOnCaptcha))
	case schedRowHeadless:
		cfg.ClaimHeadless = !cfg.ClaimHeadless
		desc = fmt.Sprintf("Run scheduled claims headless first: %s", onOff(cfg.ClaimHeadless))
	}

	h.schedule = cfg
	if h.backend == nil {
		h.statusLine = desc
		return h, nil
	}
	b := h.backend
	return h, func() tea.Msg {
		saved, err := b.SaveSchedule(cfg)
		if err != nil {
			return actionResultMsg{err: err}
		}
		return actionResultMsg{sched: &saved, status: desc}
	}
}

func (h Host) handleScheduleMouse(rel tea.MouseMsg) (tea.Model, tea.Cmd) {
	if rel.Action != tea.MouseActionPress || rel.Button != tea.MouseButtonLeft {
		return h, nil
	}
	// Rows 5..10 map to scheduleRow 0..5.
	const startY = 5
	idx := rel.Y - startY
	if idx >= 0 && idx < int(schedRowCount) {
		h.sched.cursor = scheduleRow(idx)
		return h.adjustScheduleRow(1)
	}
	return h, nil
}

func (h Host) renderSchedule(b *strings.Builder) {
	trayBadge := styleChip.Render("Tray Stopped")
	if h.daemon.Running {
		if h.daemon.Paused {
			trayBadge = styleChipWarn.Render("Tray Paused")
		} else {
			trayBadge = styleChipActive.Render("Tray Running")
		}
	}
	b.WriteString(styleTitle.Render("Schedule, Tray & Win11 Toasts") + "  " + trayBadge + "\n\n")

	nextText := "—"
	if h.daemon.Running && !h.daemon.Paused && !h.daemon.NextRun.IsZero() {
		nextText = fmt.Sprintf("%s (in %s)", h.daemon.NextRun.Format("15:04"), formatCountdown(h.daemon.NextRun))
	}
	lastText := "never"
	if !h.daemon.LastRun.IsZero() {
		lastText = formatRelativeTime(h.daemon.LastRun)
		if h.daemon.LastRunSummary != "" {
			lastText += " • " + h.daemon.LastRunSummary
		}
	}
	b.WriteString(styleMeta.Render("  Next Run: "+nextText) + "\n")
	b.WriteString(styleDim.Render("  Last Run: "+truncateText(lastText, 64)) + "\n\n")

	renderToggle := func(row scheduleRow, label string, enabled bool, note string) {
		cur := "  "
		lblStyle := styleMeta
		if h.sched.cursor == row {
			cur = styleCursor.Render("▸ ")
			lblStyle = styleTitle
		}
		onChip := styleChip.Render("On")
		offChip := styleChipActive.Render("Off")
		if enabled {
			onChip = styleChipActive.Render("On")
			offChip = styleChip.Render("Off")
		}
		b.WriteString(fmt.Sprintf("%s%-28s %s %s  %s\n",
			cur,
			lblStyle.Render(fmt.Sprintf("%-28s", label)),
			onChip,
			offChip,
			styleDim.Render(note),
		))
	}

	renderToggle(schedRowEnabled, "Auto-Claim Scheduler", h.schedule.Enabled, "Periodic background checks")

	// Interval selector row
	{
		cur := "  "
		lblStyle := styleMeta
		if h.sched.cursor == schedRowInterval {
			cur = styleCursor.Render("▸ ")
			lblStyle = styleTitle
		}
		iv := h.schedule.IntervalHours
		if iv <= 0 {
			iv = 6
		}
		var chips []string
		for _, v := range validIntervals {
			lbl := fmt.Sprintf("%dh", v)
			if v == iv {
				chips = append(chips, styleChipActive.Render(lbl))
			} else {
				chips = append(chips, styleChip.Render(lbl))
			}
		}
		b.WriteString(fmt.Sprintf("%s%-28s %s\n",
			cur,
			lblStyle.Render(fmt.Sprintf("%-28s", "Check Interval")),
			strings.Join(chips, " "),
		))
	}

	renderToggle(schedRowAutostart, "Start with Windows 11", h.schedule.StartWithWindows, "HKCU Run (no admin)")
	renderToggle(schedRowToasts, "Win11 Toast Notifications", h.schedule.ToastNotifications, "Claimed & captcha alerts")
	renderToggle(schedRowAutoOpenCaptcha, "Auto-Open Browser on Captcha", h.schedule.AutoOpenOnCaptcha, "Else wait for toast click")
	renderToggle(schedRowHeadless, "Headless Background Claims", h.schedule.ClaimHeadless, "Visible only on handoff")

	b.WriteByte('\n')
	b.WriteString(styleDim.Render("  Actions: [m] Start/Stop Tray Daemon • [p] Pause/Resume • [t] Send Test Toast") + "\n")
	b.WriteString(styleDim.Render("  Closing the TUI with [q] keeps the Windows 11 System Tray daemon running.") + "\n")
}

func onOff(v bool) string {
	if v {
		return "ON"
	}
	return "OFF"
}
