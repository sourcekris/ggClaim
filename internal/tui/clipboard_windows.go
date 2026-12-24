//go:build windows

package tui

import (
	"fmt"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	clipUser32           = windows.NewLazySystemDLL("user32.dll")
	clipKernel32         = windows.NewLazySystemDLL("kernel32.dll")
	procOpenClipboard    = clipUser32.NewProc("OpenClipboard")
	procCloseClipboard   = clipUser32.NewProc("CloseClipboard")
	procEmptyClipboard   = clipUser32.NewProc("EmptyClipboard")
	procSetClipboardData = clipUser32.NewProc("SetClipboardData")
	procGlobalAlloc      = clipKernel32.NewProc("GlobalAlloc")
	procGlobalFree       = clipKernel32.NewProc("GlobalFree")
	procGlobalLock       = clipKernel32.NewProc("GlobalLock")
	procGlobalUnlock     = clipKernel32.NewProc("GlobalUnlock")
	procRtlMoveMemory    = clipKernel32.NewProc("RtlMoveMemory")
)

// clipboardWriter is injectable for unit tests so tests never clobber the user's real clipboard.
var clipboardWriter = copyToWindowsClipboard

// SetClipboardWriterForTest overrides the clipboard writer in tests and returns a restore func.
func SetClipboardWriterForTest(fn func(string) error) func() {
	prev := clipboardWriter
	clipboardWriter = fn
	return func() { clipboardWriter = prev }
}

// copyToWindowsClipboard writes UTF-16LE text directly to the Windows 11 clipboard
// using Win32 user32/kernel32 APIs (pure Go, zero CGo, zero subprocess flash).
func copyToWindowsClipboard(text string) error {
	u16, err := windows.UTF16FromString(text)
	if err != nil {
		return fmt.Errorf("encode UTF-16: %w", err)
	}

	// Retry briefly in case Windows 11 Clipboard History momentarily holds the clipboard lock.
	opened := false
	for i := 0; i < 6; i++ {
		r, _, _ := procOpenClipboard.Call(0)
		if r != 0 {
			opened = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !opened {
		return fmt.Errorf("OpenClipboard failed (clipboard busy)")
	}
	defer procCloseClipboard.Call()

	if r, _, callErr := procEmptyClipboard.Call(); r == 0 {
		return fmt.Errorf("EmptyClipboard: %w", callErr)
	}

	const (
		gmemMoveable  = 0x0002
		cfUnicodeText = 13
	)
	byteLen := uintptr(len(u16) * 2)
	hMem, _, allocErr := procGlobalAlloc.Call(gmemMoveable, byteLen)
	if hMem == 0 {
		return fmt.Errorf("GlobalAlloc: %w", allocErr)
	}

	ptr, _, lockErr := procGlobalLock.Call(hMem)
	if ptr == 0 {
		_, _, _ = procGlobalFree.Call(hMem)
		return fmt.Errorf("GlobalLock: %w", lockErr)
	}

	_, _, _ = procRtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&u16[0])), byteLen)
	_, _, _ = procGlobalUnlock.Call(hMem)

	if r, _, setErr := procSetClipboardData.Call(cfUnicodeText, hMem); r == 0 {
		_, _, _ = procGlobalFree.Call(hMem)
		return fmt.Errorf("SetClipboardData: %w", setErr)
	}
	// Ownership of hMem transfers to Windows once SetClipboardData succeeds.
	return nil
}
