//go:build windows

package tray

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/sourcekris/ggClaim/resources"
)

var (
	modUser32                  = windows.NewLazySystemDLL("user32.dll")
	procCreateIconFromResource = modUser32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon            = modUser32.NewProc("DestroyIcon")
	procGetSystemMetrics       = modUser32.NewProc("GetSystemMetrics")
)

const (
	smCxSmIcon = 49 // recommended small/systray icon width at current Windows DPI
	smCySmIcon = 50
)

// extractICOFrame extracts the best matching PNG frame for wantSize from a
// multi-resolution Windows ICO container (falling back to the closest size).
func extractICOFrame(ico []byte, wantSize int) ([]byte, int, error) {
	if len(ico) < 6 {
		return nil, 0, fmt.Errorf("invalid ICO data: too short")
	}
	count := int(binary.LittleEndian.Uint16(ico[4:6]))
	if count <= 0 || len(ico) < 6+count*16 {
		return nil, 0, fmt.Errorf("invalid ICO directory (count=%d)", count)
	}

	bestIdx := -1
	bestSize := 0
	bestDiff := 1 << 30
	for i := 0; i < count; i++ {
		off := 6 + i*16
		sz := int(ico[off])
		if sz == 0 {
			sz = 256
		}
		diff := sz - wantSize
		if diff < 0 {
			diff = -diff
		}
		// Prefer exact match or smallest size >= wantSize for sharp downscaling.
		if bestIdx == -1 || (sz >= wantSize && bestSize < wantSize) ||
			((sz >= wantSize) == (bestSize >= wantSize) && diff < bestDiff) {
			bestIdx = i
			bestSize = sz
			bestDiff = diff
		}
	}

	off := 6 + bestIdx*16
	imgSize := int(binary.LittleEndian.Uint32(ico[off+8 : off+12]))
	imgOff := int(binary.LittleEndian.Uint32(ico[off+12 : off+16]))
	if imgOff < 0 || imgSize <= 0 || imgOff+imgSize > len(ico) {
		return nil, 0, fmt.Errorf("corrupt ICO entry %d", bestIdx)
	}
	frame := make([]byte, imgSize)
	copy(frame, ico[imgOff:imgOff+imgSize])
	return frame, bestSize, nil
}

// BuildIconPNG returns the embedded ggClaim systray PNG (at optimal DPI size).
// When alertDot is true, an amber notification badge is overlaid on the top-right
// corner to indicate pending CAPTCHA or login action.
func BuildIconPNG(alertDot bool) ([]byte, error) {
	targetSz := trayIconSize()
	pngData, _, err := extractICOFrame(resources.IconICO, targetSz)
	if err != nil {
		return nil, err
	}
	if !alertDot {
		return pngData, nil
	}

	src, err := png.Decode(bytes.NewReader(pngData))
	if err != nil {
		return nil, fmt.Errorf("decode embedded ICO PNG frame: %w", err)
	}
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)

	// Draw high-contrast amber badge dot with dark ring in top-right corner.
	sz := b.Dx()
	r := max(sz/7, 3)
	cx := sz - r - 1
	cy := r + 1
	ring := color.NRGBA{0x11, 0x18, 0x27, 0xFF}  // #111827
	amber := color.NRGBA{0xFB, 0xBF, 0x24, 0xFF} // #FBBF24
	for y := cy - r - 1; y <= cy+r+1; y++ {
		if y < 0 || y >= sz {
			continue
		}
		for x := cx - r - 1; x <= cx+r+1; x++ {
			if x < 0 || x >= sz {
				continue
			}
			dx, dy := x-cx, y-cy
			d2 := dx*dx + dy*dy
			if d2 <= r*r {
				dst.SetNRGBA(x, y, amber)
			} else if d2 <= (r+1)*(r+1) {
				dst.SetNRGBA(x, y, ring)
			}
		}
	}

	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// BuildICO returns the embedded multi-resolution resources/ggclaim.ico bytes.
func BuildICO() []byte {
	return resources.IconICO
}

func trayIconSize() int {
	cx, _, _ := procGetSystemMetrics.Call(smCxSmIcon)
	sz := int(cx)
	if sz < 16 || sz > 256 {
		return 32
	}
	// Use at least 32px frame so high-DPI tray & Windows 11 toast icons stay crisp.
	if sz < 32 {
		return 32
	}
	return sz
}

func createHICON(alertDot bool) (uintptr, error) {
	pngData, err := BuildIconPNG(alertDot)
	if err != nil {
		return 0, err
	}
	sz := trayIconSize()
	const lrDefaultColor = 0x0000
	hIcon, _, callErr := procCreateIconFromResource.Call(
		uintptr(unsafe.Pointer(&pngData[0])),
		uintptr(len(pngData)),
		1,          // fIcon = TRUE
		0x00030000, // dwVer (standard Win32 icon version)
		uintptr(sz),
		uintptr(sz),
		lrDefaultColor,
	)
	if hIcon == 0 {
		return 0, fmt.Errorf("CreateIconFromResourceEx: %w", callErr)
	}
	return hIcon, nil
}

func destroyHICON(h uintptr) {
	if h != 0 {
		_, _, _ = procDestroyIcon.Call(h)
	}
}
