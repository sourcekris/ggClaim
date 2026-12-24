//go:build windows

package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sourcekris/ggClaim/internal/tui"
)

func TestNamedPipeIPCRoundTrip(t *testing.T) {
	pipeName := fmt.Sprintf(`\\.\pipe\ggclaim-test-%d`, time.Now().UnixNano())
	paused := false

	srv := NewPipeServer(pipeName, func(_ context.Context, method string, _ json.RawMessage) (any, error) {
		switch method {
		case "ping":
			return map[string]any{"ok": true}, nil
		case "snapshot":
			return tui.Snapshot{
				Daemon: tui.DaemonStatus{Running: true, Connected: true, Paused: paused},
			}, nil
		case "toggle_pause":
			paused = !paused
			return tui.DaemonStatus{Running: true, Connected: true, Paused: paused}, nil
		default:
			return nil, fmt.Errorf("unexpected method %s", method)
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("PipeServer.Start: %v", err)
	}
	defer srv.Close()

	client, ok := ProbeDaemon(pipeName)
	if !ok {
		t.Fatalf("ProbeDaemon did not connect to live test pipe")
	}
	defer client.Close()

	snap, err := client.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if !snap.Daemon.Running || snap.Daemon.Paused {
		t.Fatalf("unexpected initial snapshot daemon state: %+v", snap.Daemon)
	}

	st, err := client.ToggleDaemonPause()
	if err != nil {
		t.Fatalf("ToggleDaemonPause: %v", err)
	}
	if !st.Paused {
		t.Fatalf("expected paused=true after toggle")
	}
}

func TestFormatAutostartCommand(t *testing.T) {
	got := FormatAutostartCommand(`C:\Program Files\ggClaim\ggclaim.exe`)
	if !strings.HasPrefix(got, `"C:\Program Files\ggClaim\ggclaim.exe"`) || !strings.HasSuffix(got, " daemon") {
		t.Fatalf("unexpected autostart command: %q", got)
	}
}
