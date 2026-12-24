package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// StartupStage identifies incremental progress during async TUI startup.
type StartupStage int

const (
	StageInit StartupStage = iota
	StageTasks
	StageTaskRunning
	StageTaskReady
	StageTaskFailed
	StageDone
)

// LoadingTaskState tracks one startup check row on the splash screen.
type LoadingTaskState int

const (
	TaskPending LoadingTaskState = iota
	TaskRunning
	TaskReady
	TaskFailed
)

// LoadingTaskItem describes one startup step displayed on the loading splash.
type LoadingTaskItem struct {
	Name   string
	Tag    string
	Detail string
	State  LoadingTaskState
}

// StartupUpdate streams live startup progress into the BubbleTea loop.
type StartupUpdate struct {
	Stage    StartupStage
	Message  string
	Items    []LoadingTaskItem
	Index    int
	Detail   string
	Snapshot *Snapshot
	Err      error
}

type loadingTickMsg time.Time
type startupUpdateMsg struct {
	update StartupUpdate
	ok     bool
}

const loadingFrameInterval = 80 * time.Millisecond

var spinnerFrames = [...]string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

type loadingState struct {
	active    bool
	updates   <-chan StartupUpdate
	startedAt time.Time
	frame     int
	status    string
	items     []LoadingTaskItem
	doneCount int
	err       error
	cancelled bool
}

func loadingTickCmd() tea.Cmd {
	return tea.Tick(loadingFrameInterval, func(t time.Time) tea.Msg {
		return loadingTickMsg(t)
	})
}

func waitStartupCmd(ch <-chan StartupUpdate) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		upd, ok := <-ch
		return startupUpdateMsg{update: upd, ok: ok}
	}
}

// NewLoadingHost creates a Host that starts in an animated ggez-style loading
// splash and transitions seamlessly to the unified Overview once StageDone arrives.
func NewLoadingHost(backend Backend, version string, updates <-chan StartupUpdate) Host {
	h := NewHost(backend, Snapshot{}, version)
	h.load = loadingState{
		active:    true,
		updates:   updates,
		startedAt: time.Now(),
		status:    "Checking stores & background tray daemon...",
	}
	return h
}

// RunLoadingHost starts the BubbleTea alt-screen TUI immediately with an animated
// splash screen while start fetches initial store catalogs & daemon state in parallel.
func RunLoadingHost(backend Backend, version string, start func(emit func(StartupUpdate), done <-chan struct{})) error {
	updates := make(chan StartupUpdate, 64)
	stopCh := make(chan struct{})

	go func() {
		defer close(updates)
		emit := func(u StartupUpdate) {
			select {
			case updates <- u:
			case <-stopCh:
			}
		}
		start(emit, stopCh)
	}()

	p := tea.NewProgram(
		NewLoadingHost(backend, version, updates),
		tea.WithAltScreen(),
		tea.WithMouseCellMotion(),
	)
	finalModel, err := p.Run()
	close(stopCh)
	if err != nil {
		return err
	}
	if h, ok := finalModel.(Host); ok {
		if h.load.cancelled {
			return nil
		}
		if h.load.err != nil {
			return h.load.err
		}
	}
	return nil
}

func (h Host) updateLoading(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		h.width = msg.Width
		h.height = msg.Height
		return h, nil

	case tea.KeyMsg:
		switch msg.String() {
		case "q", "ctrl+c", "esc":
			h.load.cancelled = true
			return h, tea.Quit
		}
		return h, nil

	case loadingTickMsg:
		if !h.load.active {
			return h, nil
		}
		h.load.frame++
		return h, loadingTickCmd()

	case startupUpdateMsg:
		if !msg.ok {
			h.load.active = false
			return h, h.startBackgroundCmds()
		}
		u := msg.update
		switch u.Stage {
		case StageInit:
			if u.Message != "" {
				h.load.status = u.Message
			}
			return h, waitStartupCmd(h.load.updates)

		case StageTasks:
			h.load.items = append([]LoadingTaskItem(nil), u.Items...)
			h.load.doneCount = 0
			for _, it := range h.load.items {
				if it.State == TaskReady || it.State == TaskFailed {
					h.load.doneCount++
				}
			}
			if u.Message != "" {
				h.load.status = u.Message
			}
			return h, waitStartupCmd(h.load.updates)

		case StageTaskRunning:
			if u.Index >= 0 && u.Index < len(h.load.items) {
				h.load.items[u.Index].State = TaskRunning
				if u.Detail != "" {
					h.load.items[u.Index].Detail = u.Detail
				}
			}
			return h, waitStartupCmd(h.load.updates)

		case StageTaskReady:
			if u.Index >= 0 && u.Index < len(h.load.items) {
				if h.load.items[u.Index].State != TaskReady && h.load.items[u.Index].State != TaskFailed {
					h.load.doneCount++
				}
				h.load.items[u.Index].State = TaskReady
				if u.Detail != "" {
					h.load.items[u.Index].Detail = u.Detail
				}
			}
			return h, waitStartupCmd(h.load.updates)

		case StageTaskFailed:
			if u.Index >= 0 && u.Index < len(h.load.items) {
				if h.load.items[u.Index].State != TaskReady && h.load.items[u.Index].State != TaskFailed {
					h.load.doneCount++
				}
				h.load.items[u.Index].State = TaskFailed
				if u.Detail != "" {
					h.load.items[u.Index].Detail = u.Detail
				}
			}
			return h, waitStartupCmd(h.load.updates)

		case StageDone:
			if u.Err != nil {
				h.load.err = u.Err
				return h, tea.Quit
			}
			if u.Snapshot != nil {
				h.applySnapshot(*u.Snapshot)
			}
			h.tab = tabOverview
			h.showHelp = false
			h.load.active = false
			return h, h.startBackgroundCmds()
		}
	}
	return h, nil
}

func (h Host) renderLoading() string {
	spin := spinnerFrames[h.load.frame%len(spinnerFrames)]
	ver := strings.TrimSpace(h.version)
	if ver != "" && !strings.HasPrefix(ver, "v") {
		ver = "v" + ver
	}

	var b strings.Builder
	b.WriteByte('\n')
	b.WriteString("  " + styleLogoTop.Render(logoLine1) + "\n")
	b.WriteString("  " + styleLogoMid.Render(logoLine2) + "   " + styleTitle.Render("ggClaim") + " " + styleLogoTop.Render(ver) + "\n")
	b.WriteString("  " + styleLogoBot.Render(logoLine3) + "   " + styleMeta.Render("Epic Games & GOG free game claimer") + "\n\n")

	elapsed := time.Since(h.load.startedAt)
	if elapsed < 0 {
		elapsed = 0
	}
	statusText := h.load.status
	if len(h.load.items) > 0 {
		statusText = fmt.Sprintf("%s  (%d/%d)", h.load.status, h.load.doneCount, len(h.load.items))
	}
	b.WriteString(fmt.Sprintf("  %s %s  %s\n",
		styleAccent.Render(spin),
		styleTitle.Render(truncateText(statusText, 58)),
		styleDim.Render(fmt.Sprintf("%.1fs", elapsed.Seconds())),
	))

	const barW = 48
	bar, pctLabel := renderLoadingBar(barW, h.load.frame, h.load.doneCount, len(h.load.items))
	b.WriteString(fmt.Sprintf("  [%s] %s\n\n", bar, styleMeta.Render(pctLabel)))

	if len(h.load.items) == 0 {
		defaults := []struct{ name, tag string }{
			{"Epic Games Store", "[epic]"},
			{"GOG.com Giveaways", "[gog]"},
			{"Local History & Vault", "[storage]"},
			{"Windows 11 Tray Daemon", "[tray]"},
		}
		b.WriteString("  " + styleMeta.Render("Initializing subsystems:") + "\n")
		for i, item := range defaults {
			dot := spinnerFrames[(h.load.frame+i*2)%len(spinnerFrames)]
			b.WriteString(fmt.Sprintf("    %s  %-30s %s\n",
				styleDim.Render(dot),
				styleMeta.Render(item.name),
				styleDim.Render(item.tag),
			))
		}
	} else {
		for i, it := range h.load.items {
			var icon, detail string
			nameStyle := styleMeta
			switch it.State {
			case TaskPending:
				icon = styleDim.Render("·")
				detail = styleDim.Render("Queued")
			case TaskRunning:
				s := spinnerFrames[(h.load.frame+i*3)%len(spinnerFrames)]
				icon = styleAccent.Render(s)
				nameStyle = styleTitle
				txt := it.Detail
				if txt == "" {
					txt = "Checking..."
				}
				detail = styleAccent.Render(truncateText(txt, 32))
			case TaskReady:
				icon = styleOK.Render("✓")
				nameStyle = styleTitle
				detail = styleOK.Render(truncateText(it.Detail, 32))
			case TaskFailed:
				icon = styleStatusErr.Render("✗")
				detail = styleStatusErr.Render(truncateText(it.Detail, 32))
			}
			tag := styleDim.Render(fmt.Sprintf("%-10s", "["+it.Tag+"]"))
			b.WriteString(fmt.Sprintf("  %s  %-28s %s %s\n",
				icon,
				nameStyle.Render(fmt.Sprintf("%-28s", truncateText(it.Name, 28))),
				tag,
				detail,
			))
		}
	}

	b.WriteString("\n  " + styleDim.Render("Checking Epic Games & GOG freebies in parallel • q / Ctrl+C cancel"))

	cardW := 88
	if h.width > 40 && h.width-2 < cardW {
		cardW = h.width - 2
	}
	card := styleBox.Width(cardW).Render(b.String())
	if h.width > 0 && h.height > 0 {
		return lipgloss.Place(h.width, h.height, lipgloss.Center, lipgloss.Center, card)
	}
	return card + "\n"
}

func renderLoadingBar(width, frame, done, total int) (string, string) {
	railStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#374151"))
	glowA := lipgloss.NewStyle().Foreground(lipgloss.Color("#38BDF8"))
	glowB := lipgloss.NewStyle().Foreground(lipgloss.Color("#60A5FA"))
	glowC := lipgloss.NewStyle().Foreground(lipgloss.Color("#818CF8"))
	fillStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#34D399"))

	if total <= 0 {
		const cometLen = 10
		span := width - cometLen
		if span < 1 {
			span = 1
		}
		cycle := span * 2
		pos := frame % cycle
		if pos > span {
			pos = cycle - pos
		}
		var sb strings.Builder
		for i := 0; i < width; i++ {
			rel := i - pos
			switch {
			case rel == 0 || rel == cometLen-1:
				sb.WriteString(glowC.Render("░"))
			case rel == 1 || rel == cometLen-2:
				sb.WriteString(glowB.Render("▒"))
			case rel >= 2 && rel <= cometLen-3:
				sb.WriteString(glowA.Render("█"))
			default:
				sb.WriteString(railStyle.Render("─"))
			}
		}
		return sb.String(), "Scanning"
	}

	pct := (done * 100) / total
	if pct > 100 {
		pct = 100
	}
	filled := (done * width) / total
	if done < total && filled < width-2 {
		shimmer := frame % 3
		var sb strings.Builder
		sb.WriteString(fillStyle.Render(strings.Repeat("█", filled)))
		tip := []string{"▓", "▒", "░"}
		for j := 0; j < 3 && filled+j < width; j++ {
			idx := (j + 3 - shimmer) % 3
			sb.WriteString(glowA.Render(tip[idx]))
		}
		rem := width - filled - 3
		if rem > 0 {
			sb.WriteString(railStyle.Render(strings.Repeat("─", rem)))
		}
		return sb.String(), fmt.Sprintf("%3d%%", pct)
	}
	var sb strings.Builder
	sb.WriteString(fillStyle.Render(strings.Repeat("█", filled)))
	if rem := width - filled; rem > 0 {
		sb.WriteString(railStyle.Render(strings.Repeat("─", rem)))
	}
	return sb.String(), fmt.Sprintf("%3d%%", pct)
}
