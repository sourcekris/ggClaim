//go:build windows

package browser

import (
	"context"
	"fmt"
	"time"

	"golang.org/x/sys/windows"
)

const profileMutexName = `Local\ggClaim-BrowserProfileLock`

type osLock struct {
	handle windows.Handle
}

// acquireOSProfileLock acquires a Windows named mutex across processes so the
// background System Tray daemon and interactive TUI/CLI never open the same
// Chrome/Edge user-data-dir concurrently.
func acquireOSProfileLock(ctx context.Context) (*osLock, error) {
	namePtr, err := windows.UTF16PtrFromString(profileMutexName)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateMutex(nil, false, namePtr)
	if h == 0 {
		return nil, fmt.Errorf("CreateMutex(%s): %w", profileMutexName, err)
	}

	for {
		event, waitErr := windows.WaitForSingleObject(h, 200)
		switch event {
		case windows.WAIT_OBJECT_0, windows.WAIT_ABANDONED:
			return &osLock{handle: h}, nil
		case uint32(windows.WAIT_TIMEOUT):
			select {
			case <-ctx.Done():
				_ = windows.CloseHandle(h)
				return nil, fmt.Errorf("waiting for active browser session to finish: %w", ctx.Err())
			case <-time.After(10 * time.Millisecond):
			}
		default:
			_ = windows.CloseHandle(h)
			return nil, fmt.Errorf("WaitForSingleObject: %w", waitErr)
		}
	}
}

func (l *osLock) release() {
	if l == nil || l.handle == 0 {
		return
	}
	_ = windows.ReleaseMutex(l.handle)
	_ = windows.CloseHandle(l.handle)
	l.handle = 0
}
