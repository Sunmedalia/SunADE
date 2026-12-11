package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"
)

const (
	ActionMuxList          = "mux.list"
	ActionMuxCapture       = "mux.capture"
	ActionMuxSend          = "mux.send"
	ActionMuxWait          = "mux.wait"
	ActionMuxExec          = "mux.exec"
	ActionMuxSplit         = "mux.split"
	ActionMuxNewWorkspace  = "mux.new_workspace"
	ActionMuxFocus         = "mux.focus"
	ActionMuxZoom          = "mux.zoom"
	ActionMuxResize        = "mux.resize"
	ActionMuxLayout        = "mux.layout"
	ActionMuxKillPane      = "mux.kill_pane"
	ActionMuxKillWorkspace = "mux.kill_workspace"
)

// ControlError is returned by Control handlers and clients to carry a machine
// readable error code (e.g., CodeControlTimeout, CodeControlNotFound).
type ControlError struct {
	Code    string
	Message string
	Payload json.RawMessage
}

func (e *ControlError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	return e.Code
}

// --- Shared Mux Control DTOs ---

type MuxAgentBadge struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type MuxCursorInfo struct {
	X       int  `json:"x"`
	Y       int  `json:"y"`
	Visible bool `json:"visible"`
}

type MuxPaneInfo struct {
	PaneID             int            `json:"paneId"`
	WorkspaceID        int            `json:"workspaceId"`
	WorkspaceTitle     string         `json:"workspaceTitle"`
	Kind               string         `json:"kind"` // "agent" | "terminal" | "code" | "review" | "overview"
	Title              string         `json:"title"`
	Focused            bool           `json:"focused"`
	Zoomed             bool           `json:"zoomed,omitempty"`
	Collapsed          bool           `json:"collapsed,omitempty"`
	Width              int            `json:"width"`
	Height             int            `json:"height"`
	CWD                string         `json:"cwd,omitempty"`
	Branch             string         `json:"branch,omitempty"`
	Worktree           bool           `json:"worktree,omitempty"`
	Foreground         string         `json:"foreground,omitempty"`
	DetectedAgent      *MuxAgentBadge `json:"detectedAgent,omitempty"`
	Idle               *bool          `json:"idle,omitempty"`
	AltScreen          bool           `json:"altScreen,omitempty"`
	Exited             bool           `json:"exited,omitempty"`
	ExitCode           int            `json:"exitCode,omitempty"`
	AgentID            string         `json:"agentId,omitempty"`
	AgentState         string         `json:"agentState,omitempty"`
	AgentTurnActive    bool           `json:"agentTurnActive,omitempty"`
	PendingPermissions int            `json:"pendingPermissions,omitempty"`
}

type MuxWorkspaceInfo struct {
	ID           int           `json:"id"`
	Title        string        `json:"title"`
	Active       bool          `json:"active"`
	Worktree     bool          `json:"worktree,omitempty"`
	WorkRoot     string        `json:"workRoot,omitempty"`
	Branch       string        `json:"branch,omitempty"`
	ActivePaneID int           `json:"activePaneId"`
	ZoomedPaneID int           `json:"zoomedPaneId,omitempty"`
	Panes        []MuxPaneInfo `json:"panes"`
}

type MuxListRequest struct {
	Workspace string `json:"workspace,omitempty"`
	Kind      string `json:"kind,omitempty"`
}

type MuxListResponse struct {
	DaemonID       string             `json:"daemonId,omitempty"`
	Root           string             `json:"root"`
	ActiveWSID     int                `json:"activeWorkspaceId"`
	ActivePaneID   int                `json:"activePaneId"`
	Workspaces     []MuxWorkspaceInfo `json:"workspaces"`
	TotalPanes     int                `json:"totalPanes"`
	TotalTerminals int                `json:"totalTerminals"`
	TotalAgents    int                `json:"totalAgents"`
}

type MuxCaptureRequest struct {
	Target          string `json:"target,omitempty"`
	ScrollbackLines int    `json:"scrollbackLines,omitempty"`
	LastLines       int    `json:"lastLines,omitempty"`
	ANSI            bool   `json:"ansi,omitempty"`
	Raw             bool   `json:"raw,omitempty"`
	SinceHash       string `json:"sinceHash,omitempty"`
}

type MuxCaptureResponse struct {
	DaemonID           string         `json:"daemonId,omitempty"`
	WorkspaceID        int            `json:"workspaceId"`
	WorkspaceTitle     string         `json:"workspaceTitle"`
	PaneID             int            `json:"paneId"`
	Kind               string         `json:"kind"`
	Focused            bool           `json:"focused"`
	Width              int            `json:"width"`
	Height             int            `json:"height"`
	Cursor             *MuxCursorInfo `json:"cursor,omitempty"`
	AltScreen          bool           `json:"altScreen,omitempty"`
	BracketedPaste     bool           `json:"bracketedPaste,omitempty"`
	CWD                string         `json:"cwd,omitempty"`
	Title              string         `json:"title,omitempty"`
	Foreground         string         `json:"foreground,omitempty"`
	DetectedAgent      *MuxAgentBadge `json:"detectedAgent,omitempty"`
	Idle               *bool          `json:"idle,omitempty"`
	Exited             bool           `json:"exited,omitempty"`
	ExitCode           int            `json:"exitCode,omitempty"`
	ScrollbackLen      int            `json:"scrollbackLen,omitempty"`
	AgentID            string         `json:"agentId,omitempty"`
	AgentState         string         `json:"agentState,omitempty"`
	AgentTurnActive    bool           `json:"agentTurnActive,omitempty"`
	PendingPermissions int            `json:"pendingPermissions,omitempty"`
	Hash               string         `json:"hash"`
	Changed            bool           `json:"changed"`
	Text               string         `json:"text"`
	Lines              []string       `json:"lines"`
}

type MuxWaitRequest struct {
	Target          string `json:"target,omitempty"`
	Match           string `json:"match,omitempty"`
	Idle            bool   `json:"idle,omitempty"`
	StableMs        int    `json:"stableMs,omitempty"`
	Exit            bool   `json:"exit,omitempty"`
	IntervalMs      int    `json:"intervalMs,omitempty"`
	TimeoutMs       int    `json:"timeoutMs,omitempty"`
	Capture         bool   `json:"capture,omitempty"`
	ScrollbackLines int    `json:"scrollbackLines,omitempty"`
	LastLines       int    `json:"lastLines,omitempty"`
}

type MuxWaitResponse struct {
	PaneID      int                 `json:"paneId"`
	WorkspaceID int                 `json:"workspaceId"`
	Matched     bool                `json:"matched"`
	Reason      string              `json:"reason"` // "match" | "idle" | "stable" | "exit" | "timeout"
	MatchedLine string              `json:"matchedLine,omitempty"`
	ElapsedMs   int64               `json:"elapsedMs"`
	Capture     *MuxCaptureResponse `json:"capture,omitempty"`
}

type MuxSendRequest struct {
	Target          string   `json:"target,omitempty"`
	Args            []string `json:"args,omitempty"`
	Literal         bool     `json:"literal,omitempty"`
	Paste           bool     `json:"paste,omitempty"`
	Enter           bool     `json:"enter,omitempty"`
	DelayMs         int      `json:"delayMs,omitempty"`
	WaitMatch       string   `json:"waitMatch,omitempty"`
	WaitIdle        bool     `json:"waitIdle,omitempty"`
	StableMs        int      `json:"stableMs,omitempty"`
	WaitExit        bool     `json:"waitExit,omitempty"`
	TimeoutMs       int      `json:"timeoutMs,omitempty"`
	Capture         bool     `json:"capture,omitempty"`
	ScrollbackLines int      `json:"scrollbackLines,omitempty"`
	LastLines       int      `json:"lastLines,omitempty"`
}

type MuxSendResponse struct {
	PaneID      int                 `json:"paneId"`
	WorkspaceID int                 `json:"workspaceId"`
	Kind        string              `json:"kind"`
	SentActions int                 `json:"sentActions"`
	Wait        *MuxWaitResponse    `json:"wait,omitempty"`
	Capture     *MuxCaptureResponse `json:"capture,omitempty"`
}

type MuxExecRequest struct {
	Target    string `json:"target,omitempty"`
	Command   string `json:"command"`
	TimeoutMs int    `json:"timeoutMs,omitempty"`
	Create    bool   `json:"create,omitempty"`
}

type MuxExecResponse struct {
	PaneID      int    `json:"paneId"`
	WorkspaceID int    `json:"workspaceId"`
	ExitCode    int    `json:"exitCode"`
	Output      string `json:"output"`
	ElapsedMs   int64  `json:"elapsedMs"`
}

type MuxSplitRequest struct {
	Target string `json:"target,omitempty"`
	Axis   string `json:"axis,omitempty"` // "horizontal" | "vertical"
	Kind   string `json:"kind,omitempty"` // "terminal" | "agent" | "code" | "review" | "overview"
	Dir    string `json:"dir,omitempty"`
	Cmd    string `json:"cmd,omitempty"`
	Title  string `json:"title,omitempty"`
	Focus  *bool  `json:"focus,omitempty"`
}

type MuxSplitResponse struct {
	Pane MuxPaneInfo `json:"pane"`
}

type MuxNewWorkspaceRequest struct {
	Title    string `json:"title,omitempty"`
	Worktree string `json:"worktree,omitempty"`
	AgentID  string `json:"agentId,omitempty"`
	Kind     string `json:"kind,omitempty"` // optional initial extra pane ("terminal")
}

type MuxNewWorkspaceResponse struct {
	Workspace MuxWorkspaceInfo `json:"workspace"`
}

type MuxTargetRequest struct {
	Target string `json:"target,omitempty"`
	Force  bool   `json:"force,omitempty"`
}

type MuxZoomRequest struct {
	Target string `json:"target,omitempty"`
	Mode   string `json:"mode,omitempty"` // "toggle" | "on" | "off"
}

type MuxZoomResponse struct {
	WorkspaceID  int  `json:"workspaceId"`
	PaneID       int  `json:"paneId"`
	Zoomed       bool `json:"zoomed"`
	ZoomedPaneID int  `json:"zoomedPaneId,omitempty"`
}

type MuxResizeRequest struct {
	Target string  `json:"target,omitempty"`
	Dir    string  `json:"dir"` // "left" | "right" | "up" | "down"
	Step   float64 `json:"step,omitempty"`
}

type MuxLayoutRequest struct {
	Workspace string `json:"workspace,omitempty"`
	Preset    string `json:"preset"` // "main-left" | "columns" | "rows" | "grid"
}

type MuxOKResponse struct {
	OK          bool   `json:"ok"`
	Message     string `json:"message,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	PaneID      int    `json:"paneId,omitempty"`
}

// Control sends a single ModeControl RPC to a running SunADE daemon socket and
// decodes its JSON response into resp (when resp is non-nil).
func Control(ctx context.Context, sockPath, action string, req any, resp any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var payload json.RawMessage
	if req != nil {
		b, err := json.Marshal(req)
		if err != nil {
			return err
		}
		payload = b
	}
	dialer := net.Dialer{Timeout: 3 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", sockPath)
	if err != nil {
		return err
	}
	defer conn.Close()

	// Cancel blocked read immediately if ctx expires or is canceled.
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.SetDeadline(time.Now())
		case <-done:
		}
	}()
	defer close(done)

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	hello := HelloRequest{
		ProtocolVersion: ProtocolVersion,
		Mode:            ModeControl,
		ControlAction:   action,
		ControlPayload:  payload,
	}
	if err := WriteJSONFrame(conn, FrameHello, hello); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	typ, raw, err := ReadFrame(conn)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	if typ != FrameWelcome {
		return fmt.Errorf("unexpected control response frame %d", typ)
	}
	var welcome WelcomeResponse
	if err := DecodeJSONFrame(raw, &welcome); err != nil {
		return err
	}
	if !welcome.OK {
		if welcome.Code != "" {
			return &ControlError{
				Code:    welcome.Code,
				Message: welcome.Error,
				Payload: welcome.ControlResult,
			}
		}
		if welcome.Error != "" {
			return errors.New(welcome.Error)
		}
		return errors.New("daemon control request failed")
	}
	if resp != nil && len(welcome.ControlResult) > 0 {
		if err := json.Unmarshal(welcome.ControlResult, resp); err != nil {
			return err
		}
	}
	return nil
}
