package tui_test

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/sourcekris/ggClaim/internal/tui"
)

func TestHostLayoutBoundsAndNavigation(t *testing.T) {
	mb := tui.NewMockBackend()
	snap, err := mb.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	h := tui.NewHost(mb, snap, "0.1.0")

	// Landing view must be Overview with version and both stores.
	v := h.View()
	for _, want := range []string{"Welcome to ggClaim", "v0.1.0", "Epic Games", "GOG.com"} {
		if !strings.Contains(v, want) {
			t.Fatalf("Overview missing %q:\n%s", want, v)
		}
	}

	// Verify every tab and help view fits cleanly in 120x30 (<= 118 cols, <= 28 rows).
	pages := []tea.KeyMsg{
		{Type: tea.KeyEsc}, // Overview
		{Type: tea.KeyF1},  // Free Games
		{Type: tea.KeyF2},  // Accounts
		{Type: tea.KeyF3},  // History
		{Type: tea.KeyF4},  // Schedule
		{Type: tea.KeyF5},  // Live Log
	}
	for _, page := range pages {
		next, _ := h.Update(page)
		h = next.(tui.Host)
		for _, help := range []bool{false, true} {
			if help {
				next, _ = h.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'h'}})
				h = next.(tui.Host)
			}
			view := h.View()
			lines := strings.Split(view, "\n")
			if len(lines) > 28 {
				t.Errorf("key=%v help=%v height=%d > 28", page, help, len(lines))
			}
			maxW := 0
			for _, ln := range lines {
				if w := lipgloss.Width(ln); w > maxW {
					maxW = w
				}
			}
			if maxW > 118 {
				t.Errorf("key=%v help=%v width=%d > 118", page, help, maxW)
			}
			if help {
				next, _ = h.Update(tea.KeyMsg{Type: tea.KeyEsc})
				h = next.(tui.Host)
			}
		}
	}

	// Verify terminal resize maximization at 120x30 and 150x42.
	for _, sz := range []struct{ w, h int }{{120, 30}, {150, 42}} {
		next, _ := h.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
		sized := next.(tui.Host)
		if gotH := len(strings.Split(sized.View(), "\n")); gotH != sz.h {
			t.Errorf("size %dx%d rendered %d rows, want %d", sz.w, sz.h, gotH, sz.h)
		}
	}
}

func TestLoadingSplashAndTransition(t *testing.T) {
	mb := tui.NewMockBackend()
	snap, _ := mb.Snapshot(context.Background())

	ch := make(chan tui.StartupUpdate, 6)
	ch <- tui.StartupUpdate{
		Stage: tui.StageTasks,
		Items: []tui.LoadingTaskItem{
			{Name: "Epic Games Store", Tag: "epic", State: tui.TaskRunning, Detail: "Fetching freebies..."},
			{Name: "GOG.com Giveaways", Tag: "gog", State: tui.TaskReady, Detail: "Checked"},
		},
	}
	ch <- tui.StartupUpdate{Stage: tui.StageTaskReady, Index: 0, Detail: "1 free now"}
	ch <- tui.StartupUpdate{Stage: tui.StageDone, Snapshot: &snap}
	close(ch)

	h := tui.NewLoadingHost(mb, "0.1.0", ch)
	next, _ := h.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	h = next.(tui.Host)

	v := h.View()
	if !strings.Contains(v, "ggClaim") || !strings.Contains(v, "Scanning") {
		t.Fatalf("expected scanning splash view:\n%s", v)
	}
	if lines := strings.Split(v, "\n"); len(lines) != 30 {
		t.Fatalf("loading view height = %d, want 30", len(lines))
	}

	batch := h.Init()().(tea.BatchMsg)
	next, _ = h.Update(batch[0]())
	h = next.(tui.Host)

	next, waitCmd := h.Update(batch[1]())
	h = next.(tui.Host)
	if !strings.Contains(h.View(), "50%") {
		t.Fatalf("expected 50%% progress:\n%s", h.View())
	}

	next, waitCmd = h.Update(waitCmd())
	h = next.(tui.Host)
	if !strings.Contains(h.View(), "100%") {
		t.Fatalf("expected 100%% progress:\n%s", h.View())
	}

	next, _ = h.Update(waitCmd())
	h = next.(tui.Host)
	if !strings.Contains(h.View(), "Welcome to ggClaim") {
		t.Fatalf("expected transition to Overview:\n%s", h.View())
	}
}

func TestMouseNavigationAndInlineEditing(t *testing.T) {
	mb := tui.NewMockBackend()
	snap, _ := mb.Snapshot(context.Background())
	h := tui.NewHost(mb, snap, "0.1.0")
	next, _ := h.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	h = next.(tui.Host)

	click := func(x, y int) {
		var cmd tea.Cmd
		next, cmd = h.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
		h = next.(tui.Host)
		if cmd != nil {
			if msg := cmd(); msg != nil {
				next, _ = h.Update(msg)
				h = next.(tui.Host)
			}
		}
	}

	// Click F1 Free Games in sidebar (row 8).
	click(10, 8)
	if !strings.Contains(h.View(), "Free Games") || !strings.Contains(h.View(), "Fortune Seller") {
		t.Fatalf("sidebar click y=8 did not open Free Games:\n%s", h.View())
	}

	// Click F2 Accounts in sidebar (row 9), start inline DPAPI credential edit ('e'), type email, cancel ('esc').
	click(10, 9)
	if !strings.Contains(h.View(), "Accounts & Sessions") {
		t.Fatalf("sidebar click y=9 did not open Accounts")
	}
	next, _ = h.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	h = next.(tui.Host)
	if !strings.Contains(h.View(), "DPAPI Credential Vault") {
		t.Fatalf("expected DPAPI credential editor open")
	}
	next, _ = h.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("user@test.com")})
	h = next.(tui.Host)
	if !strings.Contains(h.View(), "user@test.com") {
		t.Fatalf("expected typed email in editor")
	}
	next, _ = h.Update(tea.KeyMsg{Type: tea.KeyEsc})
	h = next.(tui.Host)

	// Click F4 Schedule in sidebar (row 11) and test toast ('t').
	click(10, 11)
	if !strings.Contains(h.View(), "Schedule, Tray & Win11 Toasts") {
		t.Fatalf("sidebar click y=11 did not open Schedule")
	}
	next, cmd := h.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}})
	h = next.(tui.Host)
	if cmd != nil {
		msg := cmd()
		next, _ = h.Update(msg)
		h = next.(tui.Host)
	}
	if mb.Toasted != 1 {
		t.Fatalf("expected TestToast called once, got %d", mb.Toasted)
	}

	// Open help via 'h', click main card to close.
	next, _ = h.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'h'}})
	h = next.(tui.Host)
	if !strings.Contains(h.View(), "Help —") {
		t.Fatalf("expected Help overlay")
	}
	click(60, 10)
	if strings.Contains(h.View(), "Help —") {
		t.Fatalf("clicking main card did not close Help overlay")
	}
}

func TestClickURLCopiesToClipboardWithAnimation(t *testing.T) {
	var copied []string
	restore := tui.SetClipboardWriterForTest(func(s string) error {
		copied = append(copied, s)
		return nil
	})
	defer restore()

	mb := tui.NewMockBackend()
	snap, _ := mb.Snapshot(context.Background())
	h := tui.NewHost(mb, snap, "0.1.0")
	next, _ := h.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	h = next.(tui.Host)

	// Open F1 Free Games (3 mock games -> rows 5..7, blank=8, Selected=9, URL=10 -> screen Y = 10 + 1 = 11).
	next, _ = h.Update(tea.KeyMsg{Type: tea.KeyF1})
	h = next.(tui.Host)

	next, cmd := h.Update(tea.MouseMsg{X: 55, Y: 11, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	h = next.(tui.Host)
	if len(copied) != 1 || copied[0] != "https://store.epicgames.com/en-US/p/fortune-seller" {
		t.Fatalf("expected Fortune Seller URL copied on click, got %v", copied)
	}
	if cmd == nil {
		t.Fatalf("expected copy animation tick cmd")
	}
	v := h.View()
	if !strings.Contains(v, "Copied URL to clipboard") || !strings.Contains(v, "COPIED") {
		t.Fatalf("expected animated copy banner in view:\n%s", v)
	}

	// Open F3 History (2 mock records -> rows 5..6, blank=7, URL=8 -> screen Y = 8 + 1 = 9) and click URL row.
	next, _ = h.Update(tea.KeyMsg{Type: tea.KeyF3})
	h = next.(tui.Host)
	next, _ = h.Update(tea.MouseMsg{X: 55, Y: 9, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	h = next.(tui.Host)
	if len(copied) != 2 || copied[1] != "https://store.epicgames.com/p/control" {
		t.Fatalf("expected History URL copied on click, got %v", copied)
	}
}
