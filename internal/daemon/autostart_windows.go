//go:build windows

package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const (
	runKeyPath  = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValName  = "ggClaim"
)

// FormatAutostartCommand builds the quoted HKCU Run command for ggclaim.exe daemon.
func FormatAutostartCommand(exePath string) string {
	return fmt.Sprintf(`"%s" daemon`, filepath.Clean(exePath))
}

// IsAutostartEnabled reports whether ggClaim is registered under HKCU\...\Run.
func IsAutostartEnabled() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	val, _, err := k.GetStringValue(runValName)
	return err == nil && strings.TrimSpace(val) != ""
}

// SetAutostart adds or removes ggClaim's current-user Windows 11 startup entry (no admin required).
func SetAutostart(enabled bool) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open HKCU Run key: %w", err)
	}
	defer k.Close()

	if !enabled {
		err := k.DeleteValue(runValName)
		if err == registry.ErrNotExist {
			return nil
		}
		return err
	}

	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable path: %w", err)
	}
	return k.SetStringValue(runValName, FormatAutostartCommand(exe))
}
