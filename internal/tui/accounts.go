package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/sourcekris/ggClaim/internal/store"
)

type credField int

const (
	fieldEmail credField = iota
	fieldPassword
	fieldOTP
	fieldPIN
	fieldCount
)

type accountsState struct {
	cursor      int // 0 = Epic, 1 = GOG
	editing     bool
	activeField credField
	emailBuf    string
	passBuf     string
	otpBuf      string
	pinBuf      string
}

func newAccountsState() accountsState {
	return accountsState{}
}

var accountStores = []store.StoreID{store.StoreEpic, store.StoreGOG}

func (a accountsState) selectedStore() store.StoreID {
	if a.cursor < 0 || a.cursor >= len(accountStores) {
		return store.StoreEpic
	}
	return accountStores[a.cursor]
}

func (a *accountsState) fieldCountForStore() credField {
	if a.selectedStore() == store.StoreGOG {
		return fieldOTP // GOG only uses email + password (2FA is email-only)
	}
	return fieldCount
}

func (h Host) updateAccountsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		h.acc.cursor = (h.acc.cursor - 1 + len(accountStores)) % len(accountStores)
		return h, nil
	case "down", "j":
		h.acc.cursor = (h.acc.cursor + 1) % len(accountStores)
		return h, nil
	case "1":
		h.acc.cursor = 0
		return h, nil
	case "2":
		h.acc.cursor = 1
		return h, nil
	case "l", "enter":
		return h.triggerLoginStore(h.acc.selectedStore())
	case "v":
		return h.triggerVerifySessions()
	case "e":
		h.acc.editing = true
		h.acc.activeField = fieldEmail
		h.acc.emailBuf = ""
		h.acc.passBuf = ""
		h.acc.otpBuf = ""
		h.acc.pinBuf = ""
		h.statusLine = fmt.Sprintf("Editing DPAPI credentials for %s (Tab next, Enter save, Esc cancel)", h.acc.selectedStore().DisplayName())
		return h, nil
	case "x":
		return h.triggerClearCredentials(h.acc.selectedStore())
	case "n":
		if h.backend == nil {
			return h, nil
		}
		cfg := h.schedule
		cfg.GOGUnsubscribe = !cfg.GOGUnsubscribe
		b := h.backend
		return h, func() tea.Msg {
			saved, err := b.SaveSchedule(cfg)
			if err != nil {
				return actionResultMsg{err: err}
			}
			state := "OFF"
			if saved.GOGUnsubscribe {
				state = "ON"
			}
			return actionResultMsg{
				sched:  &saved,
				status: "GOG promotional newsletter auto-unsubscribe: " + state,
			}
		}
	}
	return h, nil
}

func (h Host) handleAccountEditKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	maxFields := h.acc.fieldCountForStore()
	switch msg.Type {
	case tea.KeyEsc:
		h.acc.editing = false
		h.acc.emailBuf, h.acc.passBuf, h.acc.otpBuf, h.acc.pinBuf = "", "", "", ""
		h.statusLine = "Credential edit cancelled"
		return h, nil

	case tea.KeyTab, tea.KeyDown:
		h.acc.activeField = (h.acc.activeField + 1) % maxFields
		return h, nil

	case tea.KeyShiftTab, tea.KeyUp:
		h.acc.activeField = (h.acc.activeField - 1 + maxFields) % maxFields
		return h, nil

	case tea.KeyEnter:
		if h.acc.activeField < maxFields-1 && h.acc.emailBuf != "" && h.acc.passBuf == "" && h.acc.activeField == fieldEmail {
			h.acc.activeField = fieldPassword
			return h, nil
		}
		return h.submitAccountCredentials()

	case tea.KeyBackspace:
		buf := h.acc.currentFieldPtr()
		runes := []rune(*buf)
		if len(runes) > 0 {
			*buf = string(runes[:len(runes)-1])
		}
		return h, nil

	case tea.KeySpace:
		if h.acc.activeField == fieldPassword {
			buf := h.acc.currentFieldPtr()
			if len([]rune(*buf)) < 96 {
				*buf += " "
			}
		}
		return h, nil

	case tea.KeyRunes:
		buf := h.acc.currentFieldPtr()
		for _, r := range msg.Runes {
			if r >= 0x20 && r <= 0x7E && len([]rune(*buf)) < 96 {
				*buf += string(r)
			}
		}
		return h, nil
	}
	return h, nil
}

func (a *accountsState) currentFieldPtr() *string {
	switch a.activeField {
	case fieldPassword:
		return &a.passBuf
	case fieldOTP:
		return &a.otpBuf
	case fieldPIN:
		return &a.pinBuf
	default:
		return &a.emailBuf
	}
}

func (h Host) submitAccountCredentials() (tea.Model, tea.Cmd) {
	target := h.acc.selectedStore()
	creds := store.Credentials{
		Email:       strings.TrimSpace(h.acc.emailBuf),
		Password:    h.acc.passBuf,
		OTPSecret:   strings.TrimSpace(h.acc.otpBuf),
		ParentalPIN: strings.TrimSpace(h.acc.pinBuf),
	}
	h.acc.editing = false
	h.acc.emailBuf, h.acc.passBuf, h.acc.otpBuf, h.acc.pinBuf = "", "", "", ""
	if creds.Email == "" && creds.Password == "" && creds.OTPSecret == "" && creds.ParentalPIN == "" {
		h.statusLine = "No credential values entered"
		return h, nil
	}
	if h.backend == nil {
		return h, nil
	}
	b := h.backend
	return h, func() tea.Msg {
		sum, err := b.SaveCredentials(target, creds)
		if err != nil {
			return actionResultMsg{err: fmt.Errorf("save DPAPI credentials: %w", err)}
		}
		return actionResultMsg{
			cred:   &sum,
			status: fmt.Sprintf("Saved Windows DPAPI encrypted credentials for %s", target.DisplayName()),
		}
	}
}

func (h Host) triggerLoginStore(id store.StoreID) (tea.Model, tea.Cmd) {
	if h.backend == nil || h.busy {
		return h, nil
	}
	h.busy = true
	h.busyLabel = fmt.Sprintf("Clean browser open for %s login — close window when signed in...", id.DisplayName())
	h.errLine = ""
	b := h.backend
	return h, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		sess, err := b.LoginStore(ctx, id)
		return loginDoneMsg{session: sess, err: err}
	}
}

func (h Host) triggerVerifySessions() (tea.Model, tea.Cmd) {
	if h.backend == nil || h.busy {
		return h, nil
	}
	h.busy = true
	h.busyLabel = "Verifying Epic Games & GOG saved browser sessions..."
	h.errLine = ""
	b := h.backend
	return h, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		sessions, err := b.CheckSessions(ctx)
		return sessionsCheckedMsg{sessions: sessions, err: err}
	}
}

func (h Host) triggerClearCredentials(id store.StoreID) (tea.Model, tea.Cmd) {
	if h.backend == nil || h.busy {
		return h, nil
	}
	b := h.backend
	return h, func() tea.Msg {
		sum, err := b.ClearCredentials(id)
		if err != nil {
			return actionResultMsg{err: err}
		}
		return actionResultMsg{
			cred:   &sum,
			status: fmt.Sprintf("Cleared saved DPAPI credentials for %s", id.DisplayName()),
		}
	}
}

func (h Host) handleAccountsMouse(rel tea.MouseMsg) (tea.Model, tea.Cmd) {
	if rel.Action != tea.MouseActionPress || rel.Button != tea.MouseButtonLeft || h.acc.editing {
		return h, nil
	}
	// Epic card is rows 2..5, GOG card is rows 6..9.
	if rel.Y >= 2 && rel.Y <= 5 {
		h.acc.cursor = 0
	} else if rel.Y >= 6 && rel.Y <= 9 {
		h.acc.cursor = 1
	}
	return h, nil
}

func (h Host) renderAccounts(b *strings.Builder) {
	browserLbl := fallbackText(h.schedule.BrowserName, "System Chrome/Edge")
	b.WriteString(styleTitle.Render("Accounts & Sessions") + "  " + styleDim.Render("Browser: "+browserLbl) + "\n\n")

	for i, id := range accountStores {
		sess := h.sessionFor(id)
		cred := h.creds[id]
		cursor := "  "
		nameStyle := styleMeta
		if i == h.acc.cursor {
			cursor = styleCursor.Render("▸ ")
			nameStyle = styleTitle
		}

		var badge string
		if sess.NeedsAction {
			badge = styleChipWarn.Render("ACTION NEEDED")
		} else if sess.LoggedIn {
			badge = styleChipActive.Render("SIGNED IN")
		} else {
			badge = styleChip.Render("SIGNED OUT")
		}

		userText := "No active session (press l to sign in via browser)"
		if sess.LoggedIn {
			userText = "User: " + fallbackText(sess.Username, "signed in")
			if !sess.CheckedAt.IsZero() {
				userText += " • verified " + formatRelativeTime(sess.CheckedAt)
			}
		} else if sess.Error != "" {
			userText = truncateText(sess.Error, 58)
		}

		credParts := []string{}
		if cred.HasEmail {
			credParts = append(credParts, "Email:"+cred.EmailMasked)
		}
		if cred.HasPassword {
			credParts = append(credParts, "Pass:••••")
		}
		if cred.HasOTP {
			credParts = append(credParts, "TOTP:set")
		}
		if cred.HasParentalPIN {
			credParts = append(credParts, "PIN:set")
		}
		credText := "DPAPI Vault: not configured (browser-first cookies only)"
		if len(credParts) > 0 {
			credText = "DPAPI Vault: " + strings.Join(credParts, " • ")
		}

		b.WriteString(fmt.Sprintf("%s%s  %s  %s\n",
			cursor,
			renderStoreTag(id),
			nameStyle.Render(fmt.Sprintf("%-12s", id.DisplayName())),
			badge,
		))
		b.WriteString("    " + styleMeta.Render(userText) + "\n")
		b.WriteString("    " + styleDim.Render(credText) + "\n\n")
	}

	// GOG newsletter setting
	unsubChip := styleChip.Render("Off")
	if h.schedule.GOGUnsubscribe {
		unsubChip = styleChipActive.Render("On")
	}
	b.WriteString(fmt.Sprintf("  GOG Newsletter Auto-Unsubscribe [n]: %s\n", unsubChip))

	// Inline DPAPI credential editor
	if h.acc.editing {
		b.WriteByte('\n')
		b.WriteString(styleTitle.Render(fmt.Sprintf("  DPAPI Credential Vault — %s", h.acc.selectedStore().DisplayName())) +
			"  " + styleDim.Render("(encrypted with Windows CryptProtectData)") + "\n")
		renderField := func(f credField, label, val string, masked bool) {
			display := val
			if masked && len(val) > 0 {
				display = strings.Repeat("•", len([]rune(val)))
			}
			cur := "  "
			if h.acc.activeField == f {
				cur = styleCursor.Render("▸ ")
				display = styleEditBox.Render(display + "█")
			} else if display == "" {
				display = styleDim.Render("(leave blank to keep / skip)")
			} else {
				display = styleMeta.Render(display)
			}
			b.WriteString(fmt.Sprintf("  %s%-14s %s\n", cur, styleMeta.Render(label+":"), display))
		}
		renderField(fieldEmail, "Email", h.acc.emailBuf, false)
		renderField(fieldPassword, "Password", h.acc.passBuf, true)
		if h.acc.selectedStore() == store.StoreEpic {
			renderField(fieldOTP, "TOTP Secret", h.acc.otpBuf, true)
			renderField(fieldPIN, "Parental PIN", h.acc.pinBuf, true)
		}
	} else {
		b.WriteByte('\n')
		b.WriteString(styleDim.Render("  Tip: Press [l] to save persistent cookies; DPAPI vault is optional.") + "\n")
	}
}
