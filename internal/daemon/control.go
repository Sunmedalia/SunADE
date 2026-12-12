package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"dodo/internal/inbox"
)

const (
	ActionMuxList            = "mux.list"
	ActionMuxCapture         = "mux.capture"
	ActionMuxSend            = "mux.send"
	ActionMuxWait            = "mux.wait"
	ActionMuxExec            = "mux.exec"
	ActionMuxSplit           = "mux.split"
	ActionMuxNewWorkspace    = "mux.new_workspace"
	ActionMuxFocus           = "mux.focus"
	ActionMuxZoom            = "mux.zoom"
	ActionMuxResize          = "mux.resize"
	ActionMuxLayout          = "mux.layout"
	ActionMuxKillPane        = "mux.kill_pane"
	ActionMuxKillWorkspace   = "mux.kill_workspace"
	ActionMuxHide            = "mux.hide"
	ActionMuxShow            = "mux.show"
	ActionMuxToggle          = "mux.toggle"
	ActionMuxNewTab          = "mux.new_tab"
	ActionMuxListTabs        = "mux.list_tabs"
	ActionMuxSwitchTab       = "mux.switch_tab"
	ActionMuxRenameTab       = "mux.rename_tab"
	ActionMuxKillTab         = "mux.kill_tab"
	ActionMuxRenameWorkspace = "mux.rename_workspace"
	ActionMuxRenamePane      = "mux.rename_pane"
	ActionMuxRespawnPane     = "mux.respawn_pane"
	ActionMuxSwapPane        = "mux.swap_pane"
	ActionMuxPermissions     = "mux.permissions"
	ActionMuxApprove         = "mux.approve"
	ActionMuxAgent           = "mux.agent"
	ActionMuxOpen            = "mux.open"
	ActionMuxDumpLayout      = "mux.dump_layout"
	ActionMuxApplyLayout     = "mux.apply_layout"
	ActionMuxBatch           = "mux.batch"
	ActionMuxHook            = "mux.hook"
	ActionMuxInbox           = "mux.inbox"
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
	TabID              int            `json:"tabId,omitempty"`
	TabIndex           int            `json:"tabIndex,omitempty"`
	TabTitle           string         `json:"tabTitle,omitempty"`
	Kind               string         `json:"kind"` // "agent" | "terminal" | "files" | "diff" | "config"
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
	FeedSeq            uint64         `json:"feedSeq,omitempty"`
	ShellState         string         `json:"shellState,omitempty"`
	LastExitCode       *int           `json:"lastExitCode,omitempty"`
	AgentID            string         `json:"agentId,omitempty"`
	AgentState         string         `json:"agentState,omitempty"`
	AgentTurnActive    bool           `json:"agentTurnActive,omitempty"`
	PendingPermissions int            `json:"pendingPermissions,omitempty"`
	ExternalAgent      string         `json:"externalAgent,omitempty"`
	ExternalAgentState string         `json:"externalAgentState,omitempty"`
	ExternalAgentMsg   string         `json:"externalAgentMessage,omitempty"`
}

type MuxTabInfo struct {
	ID           int    `json:"id"`
	WorkspaceID  int    `json:"workspaceId"`
	Index        int    `json:"index"`
	Title        string `json:"title"`
	Active       bool   `json:"active"`
	ActivePaneID int    `json:"activePaneId"`
	ZoomedPaneID int    `json:"zoomedPaneId,omitempty"`
	PaneCount    int    `json:"paneCount"`
	HiddenCount  int    `json:"hiddenCount,omitempty"`
}

type MuxWorkspaceInfo struct {
	ID           int           `json:"id"`
	Title        string        `json:"title"`
	Active       bool          `json:"active"`
	Worktree     bool          `json:"worktree,omitempty"`
	WorkRoot     string        `json:"workRoot,omitempty"`
	Branch       string        `json:"branch,omitempty"`
	ActiveTabID  int           `json:"activeTabId,omitempty"`
	ActivePaneID int           `json:"activePaneId"`
	ZoomedPaneID int           `json:"zoomedPaneId,omitempty"`
	Tabs         []MuxTabInfo  `json:"tabs,omitempty"`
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
	JoinWrapped     bool   `json:"joinWrapped,omitempty"`
	LastCommand     bool   `json:"lastCommand,omitempty"`
	Full            bool   `json:"full,omitempty"`
	SinceHash       string `json:"sinceHash,omitempty"`
	SinceSeq        uint64 `json:"sinceSeq,omitempty"`
}

type MuxPermissionOption struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`
}

type MuxPermissionInfo struct {
	ID          string                `json:"id"`
	WorkspaceID int                   `json:"workspaceId"`
	PaneID      int                   `json:"paneId"`
	AgentName   string                `json:"agentName,omitempty"`
	ToolName    string                `json:"toolName,omitempty"`
	Title       string                `json:"title"`
	Detail      string                `json:"detail,omitempty"`
	Risk        string                `json:"risk,omitempty"`
	CanAlways   bool                  `json:"canAlways,omitempty"`
	Options     []MuxPermissionOption `json:"options,omitempty"`
}

type MuxAgentToolCallInfo struct {
	ID         string `json:"id,omitempty"`
	Name       string `json:"name,omitempty"`
	Title      string `json:"title,omitempty"`
	Status     string `json:"status,omitempty"`
	DurationMs int64  `json:"durationMs,omitempty"`
}

type MuxAgentCapture struct {
	AgentID           string                 `json:"agentId,omitempty"`
	AgentName         string                 `json:"agentName,omitempty"`
	ProviderID        string                 `json:"providerId,omitempty"`
	Model             string                 `json:"model,omitempty"`
	Mode              string                 `json:"mode,omitempty"`
	State             string                 `json:"state,omitempty"`
	TurnActive        bool                   `json:"turnActive"`
	LastAssistantText string                 `json:"lastAssistantText,omitempty"`
	ToolCalls         []MuxAgentToolCallInfo `json:"toolCalls,omitempty"`
	Permissions       []MuxPermissionInfo    `json:"permissions,omitempty"`
	InputTokens       int                    `json:"inputTokens,omitempty"`
	OutputTokens      int                    `json:"outputTokens,omitempty"`
	CostUSD           float64                `json:"costUsd,omitempty"`
	Verification      string                 `json:"verification,omitempty"`
	LastError         string                 `json:"lastError,omitempty"`
	Queued            []string               `json:"queued,omitempty"`
}

type MuxCaptureResponse struct {
	DaemonID           string           `json:"daemonId,omitempty"`
	WorkspaceID        int              `json:"workspaceId"`
	WorkspaceTitle     string           `json:"workspaceTitle"`
	TabID              int              `json:"tabId,omitempty"`
	PaneID             int              `json:"paneId"`
	Kind               string           `json:"kind"`
	Focused            bool             `json:"focused"`
	Width              int              `json:"width"`
	Height             int              `json:"height"`
	Cursor             *MuxCursorInfo   `json:"cursor,omitempty"`
	AltScreen          bool             `json:"altScreen,omitempty"`
	BracketedPaste     bool             `json:"bracketedPaste,omitempty"`
	CWD                string           `json:"cwd,omitempty"`
	Title              string           `json:"title,omitempty"`
	Foreground         string           `json:"foreground,omitempty"`
	DetectedAgent      *MuxAgentBadge   `json:"detectedAgent,omitempty"`
	Idle               *bool            `json:"idle,omitempty"`
	Exited             bool             `json:"exited,omitempty"`
	ExitCode           int              `json:"exitCode,omitempty"`
	ScrollbackLen      int              `json:"scrollbackLen,omitempty"`
	FeedSeq            uint64           `json:"feedSeq,omitempty"`
	ShellState         string           `json:"shellState,omitempty"`
	CmdSeq             uint64           `json:"cmdSeq,omitempty"`
	LastExitCode       *int             `json:"lastExitCode,omitempty"`
	AgentID            string           `json:"agentId,omitempty"`
	AgentState         string           `json:"agentState,omitempty"`
	AgentTurnActive    bool             `json:"agentTurnActive,omitempty"`
	PendingPermissions int              `json:"pendingPermissions,omitempty"`
	Agent              *MuxAgentCapture `json:"agent,omitempty"`
	Hash               string           `json:"hash"`
	Changed            bool             `json:"changed"`
	Text               string           `json:"text"`
	Lines              []string         `json:"lines"`
}

type MuxWaitRequest struct {
	Target          string `json:"target,omitempty"`
	Match           string `json:"match,omitempty"`
	Idle            bool   `json:"idle,omitempty"`
	Permission      bool   `json:"permission,omitempty"`
	StableMs        int    `json:"stableMs,omitempty"`
	Exit            bool   `json:"exit,omitempty"`
	IntervalMs      int    `json:"intervalMs,omitempty"`
	TimeoutMs       int    `json:"timeoutMs,omitempty"`
	Capture         bool   `json:"capture,omitempty"`
	ScrollbackLines int    `json:"scrollbackLines,omitempty"`
	LastLines       int    `json:"lastLines,omitempty"`
	JoinWrapped     bool   `json:"joinWrapped,omitempty"`
	LastCommand     bool   `json:"lastCommand,omitempty"`
	AfterSend       bool   `json:"afterSend,omitempty"`
	PreFeedSeq      uint64 `json:"preFeedSeq,omitempty"`
	PreCmdSeq       uint64 `json:"preCmdSeq,omitempty"`
}

type MuxWaitResponse struct {
	PaneID      int                 `json:"paneId"`
	WorkspaceID int                 `json:"workspaceId"`
	Matched     bool                `json:"matched"`
	Reason      string              `json:"reason"` // "match" | "idle" | "stable" | "exit" | "permission" | "timeout"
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
	WaitPermission  bool     `json:"waitPermission,omitempty"`
	StableMs        int      `json:"stableMs,omitempty"`
	WaitExit        bool     `json:"waitExit,omitempty"`
	TimeoutMs       int      `json:"timeoutMs,omitempty"`
	Capture         bool     `json:"capture,omitempty"`
	ScrollbackLines int      `json:"scrollbackLines,omitempty"`
	LastLines       int      `json:"lastLines,omitempty"`
	JoinWrapped     bool     `json:"joinWrapped,omitempty"`
	LastCommand     bool     `json:"lastCommand,omitempty"`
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
	InPane    bool   `json:"inPane,omitempty"`
}

type MuxExecResponse struct {
	PaneID      int    `json:"paneId"`
	WorkspaceID int    `json:"workspaceId"`
	ExitCode    int    `json:"exitCode"`
	Output      string `json:"output"`
	ElapsedMs   int64  `json:"elapsedMs"`
	InPane      bool   `json:"inPane,omitempty"`
}

type MuxSplitRequest struct {
	Target string  `json:"target,omitempty"`
	Axis   string  `json:"axis,omitempty"` // "horizontal" | "vertical"
	Kind   string  `json:"kind,omitempty"` // "terminal" | "agent" | "files" | "diff"
	Dir    string  `json:"dir,omitempty"`
	Cmd    string  `json:"cmd,omitempty"`
	Title  string  `json:"title,omitempty"`
	Ratio  float64 `json:"ratio,omitempty"`
	Before bool    `json:"before,omitempty"`
	Focus  *bool   `json:"focus,omitempty"`
}

type MuxSplitResponse struct {
	Pane MuxPaneInfo `json:"pane"`
}

type MuxNewWorkspaceRequest struct {
	Title    string `json:"title,omitempty"`
	Worktree string `json:"worktree,omitempty"`
	AgentID  string `json:"agentId,omitempty"`
	Kind     string `json:"kind,omitempty"` // optional initial pane kind
}

type MuxNewWorkspaceResponse struct {
	Workspace MuxWorkspaceInfo `json:"workspace"`
}

type MuxTargetRequest struct {
	Target         string `json:"target,omitempty"`
	Force          bool   `json:"force,omitempty"`
	RemoveWorktree bool   `json:"removeWorktree,omitempty"`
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
	Tab       string `json:"tab,omitempty"`
	Preset    string `json:"preset"` // "main-left" | "columns" | "rows" | "grid"
}

type MuxToggleRequest struct {
	Workspace string `json:"workspace,omitempty"`
	Kind      string `json:"kind"`
}

type MuxNewTabRequest struct {
	Workspace string `json:"workspace,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Title     string `json:"title,omitempty"`
	Focus     *bool  `json:"focus,omitempty"`
}

type MuxNewTabResponse struct {
	Tab  MuxTabInfo  `json:"tab"`
	Pane MuxPaneInfo `json:"pane"`
}

type MuxListTabsRequest struct {
	Workspace string `json:"workspace,omitempty"`
}

type MuxListTabsResponse struct {
	WorkspaceID int          `json:"workspaceId"`
	Tabs        []MuxTabInfo `json:"tabs"`
}

type MuxSwitchTabRequest struct {
	Workspace string `json:"workspace,omitempty"`
	Tab       string `json:"tab"` // tab ID, 1-based index, title, "next", "prev"
}

type MuxRenameRequest struct {
	Target    string `json:"target,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	Tab       string `json:"tab,omitempty"`
	Title     string `json:"title"`
}

type MuxKillTabRequest struct {
	Workspace string `json:"workspace,omitempty"`
	Tab       string `json:"tab,omitempty"`
	Force     bool   `json:"force,omitempty"`
}

type MuxSwapPaneRequest struct {
	Source string `json:"source,omitempty"`
	Target string `json:"target"`
}

type MuxPermissionsRequest struct {
	Target string `json:"target,omitempty"`
}

type MuxPermissionsResponse struct {
	Permissions []MuxPermissionInfo `json:"permissions"`
}

type MuxApproveRequest struct {
	Target       string `json:"target,omitempty"`
	PermissionID string `json:"permissionId,omitempty"`
	Decision     string `json:"decision"` // "allow_once" | "allow_always" | "reject" | "cancel"
}

type MuxApproveResponse struct {
	OK           bool   `json:"ok"`
	WorkspaceID  int    `json:"workspaceId"`
	PaneID       int    `json:"paneId"`
	PermissionID string `json:"permissionId"`
	Decision     string `json:"decision"`
}

type MuxAgentRequest struct {
	Target     string `json:"target,omitempty"`
	Op         string `json:"op"` // "cancel" | "mode" | "model" | "switch" | "queue" | "clear" | "compact" | "rewind"
	Value      string `json:"value,omitempty"`
	ProviderID string `json:"providerId,omitempty"`
	FollowUp   bool   `json:"followUp,omitempty"`
}

type MuxAgentResponse struct {
	OK          bool   `json:"ok"`
	WorkspaceID int    `json:"workspaceId"`
	PaneID      int    `json:"paneId"`
	Op          string `json:"op"`
	Message     string `json:"message,omitempty"`
	Mode        string `json:"mode,omitempty"`
	Model       string `json:"model,omitempty"`
	AgentID     string `json:"agentId,omitempty"`
}

type MuxOpenRequest struct {
	Target string `json:"target,omitempty"`
	Path   string `json:"path"`
	Line   int    `json:"line,omitempty"`
}

type MuxOpenResponse struct {
	OK          bool   `json:"ok"`
	WorkspaceID int    `json:"workspaceId"`
	PaneID      int    `json:"paneId"`
	Path        string `json:"path"`
	Line        int    `json:"line,omitempty"`
}

// --- Declarative Layout Spec (dump-layout / apply) ---

type MuxLayoutNodeSpec struct {
	Axis  string             `json:"axis,omitempty"` // "horizontal" | "vertical"
	Ratio float64            `json:"ratio,omitempty"`
	Left  *MuxLayoutNodeSpec `json:"left,omitempty"`
	Right *MuxLayoutNodeSpec `json:"right,omitempty"`
	// Leaf fields:
	Kind    string `json:"kind,omitempty"` // "agent" | "terminal" | "files" | "diff"
	Title   string `json:"title,omitempty"`
	Dir     string `json:"dir,omitempty"`
	Cmd     string `json:"cmd,omitempty"`
	AgentID string `json:"agentId,omitempty"`
	File    string `json:"file,omitempty"`
	Focused bool   `json:"focused,omitempty"`
}

type MuxTabLayoutSpec struct {
	Title  string             `json:"title,omitempty"`
	Active bool               `json:"active,omitempty"`
	Layout *MuxLayoutNodeSpec `json:"layout"`
}

type MuxLayoutSpec struct {
	Version   int                `json:"version"`
	Workspace string             `json:"workspace,omitempty"`
	Worktree  string             `json:"worktree,omitempty"`
	Tabs      []MuxTabLayoutSpec `json:"tabs"`
}

type MuxApplyLayoutRequest struct {
	Workspace    string        `json:"workspace,omitempty"`
	NewWorkspace bool          `json:"newWorkspace,omitempty"`
	Force        bool          `json:"force,omitempty"`
	Spec         MuxLayoutSpec `json:"spec"`
}

type MuxApplyLayoutResponse struct {
	OK        bool             `json:"ok"`
	Workspace MuxWorkspaceInfo `json:"workspace"`
}

// --- Batch RPC ---

type MuxBatchItem struct {
	Action  string          `json:"action"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

type MuxBatchRequest struct {
	Items       []MuxBatchItem `json:"items"`
	StopOnError bool           `json:"stopOnError,omitempty"`
}

type MuxBatchResult struct {
	Index  int             `json:"index"`
	Action string          `json:"action"`
	OK     bool            `json:"ok"`
	Code   string          `json:"code,omitempty"`
	Error  string          `json:"error,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
}

type MuxBatchResponse struct {
	OK      bool             `json:"ok"`
	Results []MuxBatchResult `json:"results"`
}

// --- Streaming Subscribe (events / follow) ---

type MuxSubscribeRequest struct {
	Kind            string   `json:"kind"` // "events" | "follow"
	Target          string   `json:"target,omitempty"`
	Types           []string `json:"types,omitempty"`
	ANSI            bool     `json:"ansi,omitempty"`
	ScrollbackLines int      `json:"scrollbackLines,omitempty"`
	IncludeSnapshot bool     `json:"includeSnapshot,omitempty"`
}

type MuxEvent struct {
	Seq         uint64 `json:"seq"`
	Type        string `json:"type"`
	TimestampMs int64  `json:"timestampMs"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	TabID       int    `json:"tabId,omitempty"`
	PaneID      int    `json:"paneId,omitempty"`
	ExitCode    *int   `json:"exitCode,omitempty"`
	Detail      string `json:"detail,omitempty"`
	Text        string `json:"text,omitempty"`
}

type MuxOKResponse struct {
	OK          bool   `json:"ok"`
	Message     string `json:"message,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	PaneID      int    `json:"paneId,omitempty"`
	TabID       int    `json:"tabId,omitempty"`
}

// MuxHookRequest carries an external CLI agent lifecycle event (e.g. Claude Code,
// Codex, Gemini CLI, OpenCode) forwarded via `dodo hook` / `dodo mux hook`.
type MuxHookRequest struct {
	Target        string         `json:"target,omitempty"`
	Agent         string         `json:"agent,omitempty"`
	Event         string         `json:"event"`
	Tool          string         `json:"tool,omitempty"`
	Message       string         `json:"message,omitempty"`
	FilePath      string         `json:"filePath,omitempty"`
	SessionID     string         `json:"sessionId,omitempty"`
	CWD           string         `json:"cwd,omitempty"`
	DeliverInbox  *bool          `json:"deliverInbox,omitempty"`
	AcceptContext *bool          `json:"acceptContext,omitempty"`
	FromHook      bool           `json:"fromHook,omitempty"`
	Payload       map[string]any `json:"payload,omitempty"`
}

// MuxHookResponse acknowledges an external agent hook event and optionally
// returns a policy decision when configured dodo hooks evaluated the event,
// plus optional targeted unread inbox context for the calling harness.
type MuxHookResponse struct {
	OK                bool   `json:"ok"`
	WorkspaceID       int    `json:"workspaceId,omitempty"`
	PaneID            int    `json:"paneId,omitempty"`
	Agent             string `json:"agent,omitempty"`
	State             string `json:"state,omitempty"`
	Decision          string `json:"decision,omitempty"` // "allow" | "deny" | "ask"
	Reason            string `json:"reason,omitempty"`
	Feedback          string `json:"feedback,omitempty"`
	InboxID           uint64 `json:"inboxId,omitempty"`
	AdditionalContext string `json:"additionalContext,omitempty"`
}

// MuxInboxRequest operates on Dodo's shared multi-harness inbox.
type MuxInboxRequest struct {
	Action        string   `json:"action"` // "list" | "send" | "ack" | "clear" | "path"
	Target        string   `json:"target,omitempty"`
	WorkspaceID   int      `json:"workspaceId,omitempty"`
	AllWorkspaces bool     `json:"allWorkspaces,omitempty"`
	From          string   `json:"from,omitempty"`
	To            string   `json:"to,omitempty"`
	DirectOnly    bool     `json:"directOnly,omitempty"`
	Kind          string   `json:"kind,omitempty"`
	Event         string   `json:"event,omitempty"`
	Title         string   `json:"title,omitempty"`
	Body          string   `json:"body,omitempty"`
	FilePath      string   `json:"filePath,omitempty"`
	Reader        string   `json:"reader,omitempty"`
	UnreadOnly    bool     `json:"unreadOnly,omitempty"`
	SinceID       uint64   `json:"sinceId,omitempty"`
	UpToID        uint64   `json:"upToId,omitempty"`
	IDs           []uint64 `json:"ids,omitempty"`
	Limit         int      `json:"limit,omitempty"`
}

// MuxInboxResponse returns inbox items, mutation counts, or the backing JSONL path.
type MuxInboxResponse struct {
	OK       bool            `json:"ok"`
	Path     string          `json:"path,omitempty"`
	Message  *inbox.Message  `json:"message,omitempty"`
	Messages []inbox.Message `json:"messages,omitempty"`
	Unread   int             `json:"unread,omitempty"`
	Affected int             `json:"affected,omitempty"`
}

// Control sends a single ModeControl RPC to a running Dodo daemon socket and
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

// Subscribe opens a streaming ModeSubscribe connection to a running Dodo daemon
// and invokes onEvent for every FrameEvent pushed by the server until ctx is
// canceled, the server closes the stream, or onEvent returns an error.
func Subscribe(ctx context.Context, sockPath string, req MuxSubscribeRequest, onEvent func(json.RawMessage) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	dialer := net.Dialer{Timeout: 3 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", sockPath)
	if err != nil {
		return err
	}
	defer conn.Close()

	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.SetDeadline(time.Now())
		case <-done:
		}
	}()
	defer close(done)

	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	hello := HelloRequest{
		ProtocolVersion: ProtocolVersion,
		Mode:            ModeSubscribe,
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
		return fmt.Errorf("unexpected subscribe handshake frame %d", typ)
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
		return errors.New("daemon subscribe request failed")
	}

	// Clear handshake deadline; streaming continues until ctx is canceled or server closes.
	_ = conn.SetDeadline(time.Time{})
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	if ctx.Err() != nil {
		return nil
	}

	for {
		typ, evRaw, err := ReadFrame(conn)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		switch typ {
		case FrameEvent:
			if onEvent != nil {
				if err := onEvent(evRaw); err != nil {
					return err
				}
			}
		case FrameDetach:
			return nil
		}
	}
}
