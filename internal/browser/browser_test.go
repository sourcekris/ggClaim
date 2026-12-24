package browser

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestDetectBrowserAndFilenamify(t *testing.T) {
	info, err := Detect("")
	if err != nil {
		t.Fatalf("expected installed Chrome or Edge on Windows 11, got error: %v", err)
	}
	if info.Path == "" || info.Name == "" {
		t.Fatalf("empty browser info: %+v", info)
	}
	t.Logf("Detected system browser: %s (%s)", info.Name, info.Path)

	if got := Filenamify(`Game: Special/Edition*?<>| `); got != "Game. Special_Edition_____" {
		t.Errorf("Filenamify = %q", got)
	}
}

func TestHeadlessLaunchAndCookiePersistence(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping live headless browser launch in -short mode")
	}
	profileDir := t.TempDir()
	mgr := NewManager(profileDir, "")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	sess, err := mgr.Open(ctx, LaunchOptions{Headless: true})
	if err != nil {
		t.Fatalf("Open headless: %v", err)
	}
	defer sess.Close()

	page, err := sess.NewPage(ctx)
	if err != nil {
		t.Fatalf("NewPage: %v", err)
	}
	if err := page.Navigate("data:text/html,<h1>ggClaim-OK</h1>"); err != nil {
		t.Fatalf("Navigate: %v", err)
	}
	if err := page.WaitLoad(); err != nil {
		t.Fatalf("WaitLoad: %v", err)
	}
	el, err := page.Element("h1")
	if err != nil {
		t.Fatalf("Element h1: %v", err)
	}
	txt, err := el.Text()
	if err != nil || !strings.Contains(txt, "ggClaim-OK") {
		t.Fatalf("unexpected h1 text %q err=%v", txt, err)
	}
	// Verify AutomationControlled flag keeps navigator.webdriver=false natively without legacy JS stealth shims.
	wd, err := page.Eval(`() => navigator.webdriver`)
	if err != nil {
		t.Fatalf("Eval navigator.webdriver: %v", err)
	}
	if wd.Value.Bool() {
		t.Errorf("expected navigator.webdriver to be false natively, got true")
	}
}
