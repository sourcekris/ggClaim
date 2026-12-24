//go:build windows

package tray

import (
	"fmt"
	"os/exec"
	"strings"
	"syscall"
)

// ShowStandaloneToast displays a native Windows 11 Toast notification using
// WinRT Windows.UI.Notifications via a hidden PowerShell invocation.
// Used when the System Tray icon is not currently active (e.g. standalone TUI test).
func ShowStandaloneToast(title, body string) error {
	script := buildToastPowerShell(title, body)
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("win11 toast: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func buildToastPowerShell(title, body string) string {
	escTitle := escapeXMLAndPS(title)
	escBody := escapeXMLAndPS(body)
	return fmt.Sprintf(`
[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] | Out-Null
$xml = New-Object Windows.Data.Xml.Dom.XmlDocument
$xml.LoadXml('<toast><visual><binding template="ToastText02"><text id="1">%s</text><text id="2">%s</text></binding></visual></toast>')
$toast = [Windows.UI.Notifications.ToastNotification]::new($xml)
$notifier = [Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('{1AC14E77-02E7-4E5D-B744-2EB1AE5198B7}\WindowsPowerShell\v1.0\powershell.exe')
$notifier.Show($toast)
`, escTitle, escBody)
}

func escapeXMLAndPS(s string) string {
	r := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&apos;",
		"\r", " ",
		"\n", " ",
	)
	return r.Replace(strings.TrimSpace(s))
}
