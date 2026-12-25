//go:build windows

package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/sourcekris/ggClaim/internal/epic"
	"github.com/sourcekris/ggClaim/internal/store"
	"github.com/sourcekris/ggClaim/internal/tui"
)

// DefaultPipeName is the Windows Named Pipe path connecting the BubbleTea TUI
// to the running Windows 11 System Tray daemon without touching network sockets.
const DefaultPipeName = `\\.\pipe\ggclaim-v1`

type rpcRequest struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	OK    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

type claimGameParams struct {
	Game        store.Game `json:"game"`
	DryRun      bool       `json:"dry_run"`
	ShowBrowser bool       `json:"show_browser"`
}

type claimAllParams struct {
	Filter      store.StoreID `json:"filter"`
	DryRun      bool          `json:"dry_run"`
	ShowBrowser bool          `json:"show_browser"`
}

type storeIDParams struct {
	Store store.StoreID `json:"store"`
	URL   string        `json:"url,omitempty"`
}

type saveCredsParams struct {
	Store store.StoreID     `json:"store"`
	Creds store.Credentials `json:"creds"`
}

// Handler executes RPC methods inside the daemon process.
type Handler func(ctx context.Context, method string, params json.RawMessage) (any, error)

// PipeServer listens for local Windows Named Pipe JSON-RPC connections.
type PipeServer struct {
	pipeName string
	handler  Handler
	stopping atomic.Bool
	wg       sync.WaitGroup
}

// NewPipeServer creates a named-pipe RPC server bound to pipeName (or DefaultPipeName).
func NewPipeServer(pipeName string, handler Handler) *PipeServer {
	if pipeName == "" {
		pipeName = DefaultPipeName
	}
	return &PipeServer{pipeName: pipeName, handler: handler}
}

// Start begins accepting local named pipe connections in the background.
func (s *PipeServer) Start(ctx context.Context) error {
	// Verify we can create the first pipe instance immediately.
	h, err := createPipeInstance(s.pipeName)
	if err != nil {
		return err
	}
	s.wg.Add(1)
	go s.acceptLoop(ctx, h)
	return nil
}

// Close stops accepting new clients and waits for active requests to complete.
func (s *PipeServer) Close() {
	if !s.stopping.CompareAndSwap(false, true) {
		return
	}
	// Unblock ConnectNamedPipe cleanly by briefly dialing our own pipe.
	if f, err := dialPipe(s.pipeName, 200*time.Millisecond); err == nil {
		_ = f.Close()
	}
	s.wg.Wait()
}

func (s *PipeServer) acceptLoop(ctx context.Context, first windows.Handle) {
	defer s.wg.Done()
	h := first
	for {
		if h == windows.InvalidHandle {
			if s.stopping.Load() || ctx.Err() != nil {
				return
			}
			var err error
			h, err = createPipeInstance(s.pipeName)
			if err != nil {
				time.Sleep(100 * time.Millisecond)
				continue
			}
		}

		err := windows.ConnectNamedPipe(h, nil)
		if err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
			_ = windows.CloseHandle(h)
			h = windows.InvalidHandle
			if s.stopping.Load() || ctx.Err() != nil {
				return
			}
			continue
		}
		if s.stopping.Load() || ctx.Err() != nil {
			_ = windows.DisconnectNamedPipe(h)
			_ = windows.CloseHandle(h)
			return
		}

		connHandle := h
		h = windows.InvalidHandle
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.serveConn(ctx, connHandle)
		}()
	}
}

func (s *PipeServer) serveConn(ctx context.Context, h windows.Handle) {
	f := os.NewFile(uintptr(h), s.pipeName)
	defer func() {
		_ = windows.FlushFileBuffers(h)
		_ = windows.DisconnectNamedPipe(h)
		_ = f.Close()
	}()

	reader := bufio.NewReaderSize(f, 64*1024)
	line, err := reader.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return
	}

	var req rpcRequest
	if err := json.Unmarshal(line, &req); err != nil {
		writeRPCResponse(f, rpcResponse{OK: false, Error: "invalid request: " + err.Error()})
		return
	}

	data, err := s.handler(ctx, req.Method, req.Params)
	if err != nil {
		writeRPCResponse(f, rpcResponse{OK: false, Error: err.Error()})
		return
	}
	var raw json.RawMessage
	if data != nil {
		raw, err = json.Marshal(data)
		if err != nil {
			writeRPCResponse(f, rpcResponse{OK: false, Error: err.Error()})
			return
		}
	}
	writeRPCResponse(f, rpcResponse{OK: true, Data: raw})
}

func writeRPCResponse(f *os.File, resp rpcResponse) {
	b, _ := json.Marshal(resp)
	b = append(b, '\n')
	_, _ = f.Write(b)
}

func createPipeInstance(name string) (windows.Handle, error) {
	pName, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return windows.InvalidHandle, err
	}
	const (
		pipeAccessDuplex      = 0x00000003
		pipeTypeByte          = 0x00000000
		pipeReadmodeByte      = 0x00000000
		pipeWait              = 0x00000000
		pipeUnlimitedInstance = 255
		bufSize               = 64 * 1024
	)
	h, err := windows.CreateNamedPipe(
		pName,
		pipeAccessDuplex,
		pipeTypeByte|pipeReadmodeByte|pipeWait,
		pipeUnlimitedInstance,
		bufSize,
		bufSize,
		0,
		nil,
	)
	if err != nil {
		return windows.InvalidHandle, fmt.Errorf("CreateNamedPipe(%s): %w", name, err)
	}
	return h, nil
}

var procWaitNamedPipeW = windows.NewLazySystemDLL("kernel32.dll").NewProc("WaitNamedPipeW")

func waitNamedPipe(name *uint16, timeoutMs uint32) {
	_, _, _ = procWaitNamedPipeW.Call(uintptr(unsafe.Pointer(name)), uintptr(timeoutMs))
}

func dialPipe(name string, timeout time.Duration) (*os.File, error) {
	pName, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	for {
		h, err := windows.CreateFile(
			pName,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			0,
			0,
		)
		if err == nil {
			return os.NewFile(uintptr(h), name), nil
		}
		if time.Now().After(deadline) {
			return nil, err
		}
		if errors.Is(err, windows.ERROR_PIPE_BUSY) {
			waitNamedPipe(pName, 100)
			continue
		}
		return nil, err
	}
}

// IPCClient connects a BubbleTea TUI to a running ggclaim daemon over DefaultPipeName.
type IPCClient struct {
	pipeName string
	events   chan store.LogEvent
	stopCh   chan struct{}
	stopOnce sync.Once
	lastLog  time.Time
}

// ProbeDaemon checks whether a ggClaim tray daemon is actively listening on pipeName.
func ProbeDaemon(pipeName string) (*IPCClient, bool) {
	if pipeName == "" {
		pipeName = DefaultPipeName
	}
	c := &IPCClient{
		pipeName: pipeName,
		events:   make(chan store.LogEvent, 128),
		stopCh:   make(chan struct{}),
	}
	var pong map[string]any
	if err := c.call("ping", nil, &pong, 300*time.Millisecond); err != nil {
		return nil, false
	}
	go c.pollLogsLoop()
	return c, true
}

// Close stops background log polling for this IPC client.
func (c *IPCClient) Close() {
	c.stopOnce.Do(func() { close(c.stopCh) })
}

func (c *IPCClient) pollLogsLoop() {
	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-c.stopCh:
			return
		case <-ticker.C:
			var snap tui.Snapshot
			if err := c.call("snapshot", nil, &snap, 2*time.Second); err != nil {
				continue
			}
			for _, ev := range snap.Logs {
				if ev.Timestamp.After(c.lastLog) {
					c.lastLog = ev.Timestamp
					select {
					case c.events <- ev:
					default:
					}
				}
			}
		}
	}
}

func (c *IPCClient) call(method string, params any, out any, dialTimeout time.Duration) error {
	if dialTimeout <= 0 {
		dialTimeout = 2 * time.Second
	}
	f, err := dialPipe(c.pipeName, dialTimeout)
	if err != nil {
		return err
	}
	defer f.Close()

	var rawParams json.RawMessage
	if params != nil {
		rawParams, err = json.Marshal(params)
		if err != nil {
			return err
		}
	}
	reqBytes, err := json.Marshal(rpcRequest{Method: method, Params: rawParams})
	if err != nil {
		return err
	}
	reqBytes = append(reqBytes, '\n')
	if _, err := f.Write(reqBytes); err != nil {
		return err
	}

	reader := bufio.NewReaderSize(f, 64*1024)
	line, err := reader.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return fmt.Errorf("read daemon reply (%s): %w", method, err)
	}

	var resp rpcResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		return fmt.Errorf("decode daemon reply (%s): %w", method, err)
	}
	if !resp.OK {
		return errors.New(resp.Error)
	}
	if out != nil && len(resp.Data) > 0 {
		if err := json.Unmarshal(resp.Data, out); err != nil {
			return fmt.Errorf("unmarshal daemon data (%s): %w", method, err)
		}
	}
	return nil
}

// --- tui.Backend implementation over Named Pipe IPC ---

func (c *IPCClient) Snapshot(_ context.Context) (tui.Snapshot, error) {
	var snap tui.Snapshot
	err := c.call("snapshot", nil, &snap, 2*time.Second)
	for _, ev := range snap.Logs {
		if ev.Timestamp.After(c.lastLog) {
			c.lastLog = ev.Timestamp
		}
	}
	return snap, err
}

func (c *IPCClient) RefreshFreeGames(_ context.Context) ([]store.Game, error) {
	var games []store.Game
	err := c.call("refresh", nil, &games, 2*time.Second)
	return games, err
}

func (c *IPCClient) CheckSessions(_ context.Context) ([]store.SessionState, error) {
	var sessions []store.SessionState
	err := c.call("check_sessions", nil, &sessions, 2*time.Second)
	return sessions, err
}

func (c *IPCClient) LoginStore(_ context.Context, id store.StoreID) (store.SessionState, error) {
	var st store.SessionState
	err := c.call("login", storeIDParams{Store: id}, &st, 2*time.Second)
	return st, err
}

func (c *IPCClient) ClaimGame(_ context.Context, game store.Game, dryRun, showBrowser bool) (store.ClaimResult, error) {
	var res store.ClaimResult
	err := c.call("claim_game", claimGameParams{Game: game, DryRun: dryRun, ShowBrowser: showBrowser}, &res, 2*time.Second)
	return res, err
}

func (c *IPCClient) ClaimAll(_ context.Context, filter store.StoreID, dryRun, showBrowser bool) ([]store.ClaimResult, error) {
	var res []store.ClaimResult
	err := c.call("claim_all", claimAllParams{Filter: filter, DryRun: dryRun, ShowBrowser: showBrowser}, &res, 2*time.Second)
	return res, err
}

func (c *IPCClient) OpenURL(u string) error {
	if epic.LauncherInstalled() && (len(u) > 0 && (u == epic.StoreFreeURL || containsFold(u, "store.epicgames.com"))) {
		return epic.OpenInLauncher(u)
	}
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", u).Start()
}

func containsFold(s, sub string) bool {
	if len(sub) > len(s) {
		return false
	}
	for i := 0; i+len(sub) <= len(s); i++ {
		match := true
		for j := 0; j < len(sub); j++ {
			a, b := s[i+j], sub[j]
			if a >= 'A' && a <= 'Z' {
				a += 'a' - 'A'
			}
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if a != b {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func (c *IPCClient) OpenBrowserForAction(_ context.Context, id store.StoreID, u string) error {
	return c.call("open_action_browser", storeIDParams{Store: id, URL: u}, nil, 2*time.Second)
}

func (c *IPCClient) OpenScreenshotsDir() error {
	return c.call("open_screenshots", nil, nil, 2*time.Second)
}

func (c *IPCClient) ExportHistory() (string, error) {
	var path string
	err := c.call("export_history", nil, &path, 2*time.Second)
	return path, err
}

func (c *IPCClient) SaveSchedule(cfg tui.ScheduleConfig) (tui.ScheduleConfig, error) {
	var saved tui.ScheduleConfig
	err := c.call("save_schedule", cfg, &saved, 2*time.Second)
	return saved, err
}

func (c *IPCClient) SaveCredentials(id store.StoreID, creds store.Credentials) (tui.CredentialSummary, error) {
	var sum tui.CredentialSummary
	err := c.call("save_creds", saveCredsParams{Store: id, Creds: creds}, &sum, 2*time.Second)
	return sum, err
}

func (c *IPCClient) ClearCredentials(id store.StoreID) (tui.CredentialSummary, error) {
	var sum tui.CredentialSummary
	err := c.call("clear_creds", storeIDParams{Store: id}, &sum, 2*time.Second)
	return sum, err
}

func (c *IPCClient) ToggleDaemonPause() (tui.DaemonStatus, error) {
	var st tui.DaemonStatus
	err := c.call("toggle_pause", nil, &st, 2*time.Second)
	return st, err
}

func (c *IPCClient) StartTrayDaemon() (tui.DaemonStatus, error) {
	var snap tui.Snapshot
	if err := c.call("snapshot", nil, &snap, 500*time.Millisecond); err == nil {
		return snap.Daemon, nil
	}
	return SpawnDetachedDaemon()
}

func (c *IPCClient) StopTrayDaemon() (tui.DaemonStatus, error) {
	_ = c.call("stop", nil, nil, 1*time.Second)
	return tui.DaemonStatus{Running: false, Connected: false}, nil
}

func (c *IPCClient) TestToast() error {
	return c.call("test_toast", nil, nil, 2*time.Second)
}

func (c *IPCClient) Events() <-chan store.LogEvent { return c.events }

// SpawnDetachedDaemon launches `ggclaim.exe daemon` cleanly with CREATE_NO_WINDOW
// so the System Tray icon runs with zero visible console window.
func SpawnDetachedDaemon() (tui.DaemonStatus, error) {
	exe, err := os.Executable()
	if err != nil {
		return tui.DaemonStatus{}, err
	}
	const (
		detachedProcess = 0x00000008
		createNoWindow  = 0x08000000
	)
	cmd := exec.Command(exe, "daemon")
	cmd.Dir = filepath.Dir(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: detachedProcess | createNoWindow,
	}
	if err := cmd.Start(); err != nil {
		return tui.DaemonStatus{}, fmt.Errorf("spawn tray daemon: %w", err)
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()

	// Wait briefly for the Named Pipe server to come online.
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if client, ok := ProbeDaemon(DefaultPipeName); ok {
			snap, err := client.Snapshot(context.Background())
			client.Close()
			if err == nil {
				return snap.Daemon, nil
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	return tui.DaemonStatus{Running: true, TrayPID: pid}, nil
}

// OpenTUITerminal launches the BubbleTea TUI inside Windows Terminal (wt.exe) if available,
// falling back to a standard Windows console window.
func OpenTUITerminal() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if wtPath, err := exec.LookPath("wt.exe"); err == nil {
		cmd := exec.Command(wtPath, "new-tab", "--title", "ggClaim", exe, "tui")
		return cmd.Start()
	}
	cmd := exec.Command("cmd.exe", "/c", "start", "ggClaim", exe, "tui")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Start()
}
