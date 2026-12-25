//go:build windows

package epic

import (
	"fmt"
	"net/url"
	"os/exec"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// LauncherInstalled reports whether the Epic Games Launcher URI protocol handler
// (com.epicgames.launcher://) is registered on this Windows 11 machine.
func LauncherInstalled() bool {
	k, err := registry.OpenKey(registry.CLASSES_ROOT, `com.epicgames.launcher\shell\open\command`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	val, _, err := k.GetStringValue("")
	return err == nil && strings.TrimSpace(val) != ""
}

// LauncherURI converts a store.epicgames.com URL into a native Epic Games Launcher
// deep-link URI (com.epicgames.launcher://store/...).
func LauncherURI(storeURL string) string {
	raw := strings.TrimSpace(storeURL)
	if raw == "" {
		return "com.epicgames.launcher://store/free-games"
	}
	if strings.HasPrefix(strings.ToLower(raw), "com.epicgames.launcher://") {
		return raw
	}

	u, err := url.Parse(raw)
	if err != nil {
		return "com.epicgames.launcher://store/free-games"
	}

	// Clean path segments and strip optional locale prefix like /en-US/.
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) > 0 && isLocaleSegment(parts[0]) {
		parts = parts[1:]
	}
	if len(parts) == 0 {
		return "com.epicgames.launcher://store/free-games"
	}
	// Strip leading "store" if already present in URL path.
	if strings.EqualFold(parts[0], "store") {
		parts = parts[1:]
	}
	if len(parts) == 0 {
		return "com.epicgames.launcher://store/free-games"
	}

	return "com.epicgames.launcher://store/" + strings.Join(parts, "/")
}

// OpenInLauncher opens an Epic Games Store URL directly inside the installed
// Windows Epic Games Launcher desktop application.
func OpenInLauncher(storeURL string) error {
	if !LauncherInstalled() {
		return fmt.Errorf("Epic Games Launcher is not installed")
	}
	uri := LauncherURI(storeURL)
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", uri).Start()
}

func isLocaleSegment(seg string) bool {
	// Matches e.g. "en-US", "de", "pt-BR", "zh-CN".
	if len(seg) == 2 {
		return seg[0] >= 'a' && seg[0] <= 'z' && seg[1] >= 'a' && seg[1] <= 'z'
	}
	if len(seg) == 5 && seg[2] == '-' {
		return true
	}
	return false
}
