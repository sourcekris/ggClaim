package gog

import (
	"os"
	"path/filepath"

	"github.com/sourcekris/ggClaim/internal/browser"
)

func saveRawPNG(baseDir, subdir, name string, data []byte) (string, error) {
	dir := filepath.Join(baseDir, subdir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	dest := filepath.Join(dir, browser.Filenamify(name)+".png")
	if err := os.WriteFile(dest, data, 0o644); err != nil {
		return "", err
	}
	return dest, nil
}
