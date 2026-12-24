//go:build windows

package browser

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-rod/rod/lib/launcher"
)

// Info describes a locally installed Chromium-based browser on Windows 11.
type Info struct {
	Name string
	Path string
}

// Detect finds an installed Windows 11 browser (Chrome, Edge, or Brave) without
// downloading any external Chromium binary. If overridePath exists, it is used first.
func Detect(overridePath string) (Info, error) {
	if p := strings.TrimSpace(overridePath); p != "" {
		if fileExists(p) {
			return Info{Name: friendlyName(p), Path: p}, nil
		}
		return Info{}, fmt.Errorf("configured browser path does not exist: %s", p)
	}

	pf := os.Getenv("ProgramFiles")
	pf86 := os.Getenv("ProgramFiles(x86)")
	local := os.Getenv("LocalAppData")

	candidates := []Info{
		{Name: "Google Chrome", Path: filepath.Join(pf, "Google", "Chrome", "Application", "chrome.exe")},
		{Name: "Google Chrome", Path: filepath.Join(pf86, "Google", "Chrome", "Application", "chrome.exe")},
		{Name: "Google Chrome", Path: filepath.Join(local, "Google", "Chrome", "Application", "chrome.exe")},
		{Name: "Microsoft Edge", Path: filepath.Join(pf86, "Microsoft", "Edge", "Application", "msedge.exe")},
		{Name: "Microsoft Edge", Path: filepath.Join(pf, "Microsoft", "Edge", "Application", "msedge.exe")},
		{Name: "Brave Browser", Path: filepath.Join(pf, "BraveSoftware", "Brave-Browser", "Application", "brave.exe")},
		{Name: "Brave Browser", Path: filepath.Join(local, "BraveSoftware", "Brave-Browser", "Application", "brave.exe")},
	}

	for _, c := range candidates {
		if c.Path != "" && fileExists(c.Path) {
			return c, nil
		}
	}

	if p, ok := launcher.LookPath(); ok && fileExists(p) {
		return Info{Name: friendlyName(p), Path: p}, nil
	}

	return Info{}, fmt.Errorf("no installed Chrome, Edge, or Brave browser found on Windows 11")
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func friendlyName(p string) string {
	lower := strings.ToLower(filepath.Base(p))
	switch {
	case strings.Contains(lower, "chrome"):
		return "Google Chrome"
	case strings.Contains(lower, "msedge"):
		return "Microsoft Edge"
	case strings.Contains(lower, "brave"):
		return "Brave Browser"
	default:
		return filepath.Base(p)
	}
}
