//go:build windows

package tray

import (
	"bytes"
	"strings"
	"testing"
	"unsafe"
)

func TestNotifyIconDataStructSizeAndIconCreation(t *testing.T) {
	// Exact MSVC x64 sizeof(NOTIFYICONDATAW) is 976 bytes.
	if got := unsafe.Sizeof(notifyIconDataW{}); got != 976 {
		t.Fatalf("sizeof(notifyIconDataW) = %d, want 976 (Windows amd64 ABI)", got)
	}

	ico := BuildICO()
	if len(ico) < 100 || !bytes.HasPrefix(ico, []byte{0, 0, 1, 0}) {
		t.Fatalf("invalid embedded resources/ggclaim.ico header: len=%d", len(ico))
	}

	// Verify multi-size frame extraction across standard Windows 11 icon sizes.
	for _, sz := range []int{16, 24, 32, 48, 64, 256} {
		frame, gotSz, err := extractICOFrame(ico, sz)
		if err != nil || len(frame) == 0 || gotSz != sz {
			t.Fatalf("extractICOFrame(%d): gotSz=%d len=%d err=%v", sz, gotSz, len(frame), err)
		}
	}

	// Verify Win32 accepts our embedded icon bytes (normal + alert dot) via CreateIconFromResourceEx.
	for _, alert := range []bool{false, true} {
		hIcon, err := createHICON(alert)
		if err != nil {
			t.Fatalf("createHICON(alert=%v): %v", alert, err)
		}
		if hIcon == 0 {
			t.Fatalf("createHICON(alert=%v) returned 0", alert)
		}
		destroyHICON(hIcon)
	}

	esc := escapeXMLAndPS(`Claimed "Game & DLC" <Free> 'Now'`)
	if strings.ContainsAny(esc, "<>&'\"") && !strings.Contains(esc, "&amp;") {
		t.Fatalf("escapeXMLAndPS failed: %q", esc)
	}
}
