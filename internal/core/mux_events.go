package core

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/daemon"
)

type muxSubscriber struct {
	paneID int // 0 = all panes; >0 = only events for this pane
	ch     chan daemon.MuxEvent
}

// muxEventBus provides lightweight, non-blocking fan-out for workspace/pane/agent
// lifecycle and output notifications so muxWait and ModeSubscribe never busy-poll.
type muxEventBus struct {
	mu     sync.RWMutex
	subs   map[uint64]*muxSubscriber
	nextID uint64
	seq    atomic.Uint64
}

func newMuxEventBus() *muxEventBus {
	return &muxEventBus{
		subs: make(map[uint64]*muxSubscriber),
	}
}

func (b *muxEventBus) Publish(ev daemon.MuxEvent) {
	if b == nil {
		return
	}
	ev.Seq = b.seq.Add(1)
	if ev.TimestampMs == 0 {
		ev.TimestampMs = time.Now().UnixMilli()
	}
	b.mu.RLock()
	for _, sub := range b.subs {
		if sub.paneID > 0 && ev.PaneID != sub.paneID {
			continue
		}
		select {
		case sub.ch <- ev:
		default:
			// Slow subscriber: drop oldest item and enqueue latest so waiters always wake.
			select {
			case <-sub.ch:
			default:
			}
			select {
			case sub.ch <- ev:
			default:
			}
		}
	}
	b.mu.RUnlock()
}

func (b *muxEventBus) Subscribe(paneID, bufSize int) (<-chan daemon.MuxEvent, func()) {
	if bufSize <= 0 {
		bufSize = 64
	}
	sub := &muxSubscriber{
		paneID: paneID,
		ch:     make(chan daemon.MuxEvent, bufSize),
	}
	b.mu.Lock()
	b.nextID++
	id := b.nextID
	b.subs[id] = sub
	b.mu.Unlock()
	cancel := func() {
		b.mu.Lock()
		delete(b.subs, id)
		b.mu.Unlock()
	}
	return sub.ch, cancel
}

func (m *WorkspaceManager) publishEvent(ev daemon.MuxEvent) {
	if m != nil && m.events != nil {
		m.events.Publish(ev)
	}
}

// HandleSubscribeRPC implements daemon.Server.SetSubscribeHandler for
// `dodo mux events` and `dodo mux follow`.
func (m *WorkspaceManager) HandleSubscribeRPC(ctx context.Context, payload json.RawMessage, emit func(json.RawMessage) error) error {
	var req daemon.MuxSubscribeRequest
	if err := decodeOptionalJSON(payload, &req); err != nil {
		return invalidControl(err.Error())
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind == "" {
		kind = "events"
	}
	switch kind {
	case "events":
		return m.handleSubscribeEvents(ctx, req, emit)
	case "follow":
		return m.handleSubscribeFollow(ctx, req, emit)
	default:
		return invalidControl("unknown subscribe kind " + req.Kind)
	}
}

func (m *WorkspaceManager) handleSubscribeEvents(ctx context.Context, req daemon.MuxSubscribeRequest, emit func(json.RawMessage) error) error {
	filterPaneID := 0
	if strings.TrimSpace(req.Target) != "" {
		target := m.preResolveAgentPredicate(req.Target)
		m.mu.RLock()
		_, p, err := m.resolveTargetLocked(target)
		if err != nil {
			m.mu.RUnlock()
			return err
		}
		if p != nil {
			filterPaneID = p.ID
		}
		m.mu.RUnlock()
	}
	typeFilter := make(map[string]bool, len(req.Types))
	for _, t := range req.Types {
		t = strings.TrimSpace(t)
		if t != "" {
			typeFilter[t] = true
		}
	}

	evCh, unsub := m.events.Subscribe(filterPaneID, 128)
	defer unsub()

	// Complete handshake immediately after validation so quiet streams don't time out.
	if err := emit(nil); err != nil {
		return err
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case ev := <-evCh:
			if filterPaneID > 0 && ev.PaneID != filterPaneID {
				continue
			}
			if len(typeFilter) > 0 && !typeFilter[ev.Type] {
				continue
			}
			raw, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			if err := emit(raw); err != nil {
				return err
			}
		}
	}
}

func (m *WorkspaceManager) handleSubscribeFollow(ctx context.Context, req daemon.MuxSubscribeRequest, emit func(json.RawMessage) error) error {
	target := m.preResolveAgentPredicate(req.Target)
	m.mu.RLock()
	ws, p, err := m.resolveTargetLocked(target)
	if err != nil {
		m.mu.RUnlock()
		return err
	}
	paneID := p.ID
	wsID := ws.ID
	m.mu.RUnlock()

	evCh, unsub := m.events.Subscribe(paneID, 64)
	defer unsub()

	if err := emit(nil); err != nil {
		return err
	}

	targetSpec := "%" + intToStr(paneID)
	scrollback := req.ScrollbackLines
	if scrollback <= 0 {
		scrollback = 200
	}
	capReq := daemon.MuxCaptureRequest{
		Target:          targetSpec,
		ScrollbackLines: scrollback,
		ANSI:            req.ANSI,
	}

	prevCap, err := m.muxCapture(capReq)
	if err != nil {
		return err
	}
	prevLines := prevCap.Lines
	prevHash := prevCap.Hash

	if req.IncludeSnapshot && prevCap.Text != "" {
		raw, _ := json.Marshal(daemon.MuxEvent{
			Type:        "pane.snapshot",
			TimestampMs: time.Now().UnixMilli(),
			WorkspaceID: wsID,
			PaneID:      paneID,
			Text:        prevCap.Text,
		})
		if err := emit(raw); err != nil {
			return err
		}
	}
	if prevCap.Exited {
		ec := prevCap.ExitCode
		raw, _ := json.Marshal(daemon.MuxEvent{
			Type:        "pane.exited",
			TimestampMs: time.Now().UnixMilli(),
			WorkspaceID: wsID,
			PaneID:      paneID,
			ExitCode:    &ec,
		})
		_ = emit(raw)
		return nil
	}

	emitDelta := func() (done bool, err error) {
		cur, capErr := m.muxCapture(capReq)
		if capErr != nil {
			// Pane was closed.
			raw, _ := json.Marshal(daemon.MuxEvent{
				Type:        "pane.closed",
				TimestampMs: time.Now().UnixMilli(),
				WorkspaceID: wsID,
				PaneID:      paneID,
			})
			_ = emit(raw)
			return true, nil
		}
		if cur.Hash != prevHash {
			delta := diffAppendedLines(prevLines, cur.Lines)
			prevLines = cur.Lines
			prevHash = cur.Hash
			if delta != "" {
				raw, _ := json.Marshal(daemon.MuxEvent{
					Type:        "pane.output",
					TimestampMs: time.Now().UnixMilli(),
					WorkspaceID: cur.WorkspaceID,
					PaneID:      cur.PaneID,
					Text:        delta,
				})
				if err := emit(raw); err != nil {
					return true, err
				}
			}
		}
		if cur.Exited {
			ec := cur.ExitCode
			raw, _ := json.Marshal(daemon.MuxEvent{
				Type:        "pane.exited",
				TimestampMs: time.Now().UnixMilli(),
				WorkspaceID: cur.WorkspaceID,
				PaneID:      cur.PaneID,
				ExitCode:    &ec,
			})
			_ = emit(raw)
			return true, nil
		}
		return false, nil
	}

	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case ev := <-evCh:
			if ev.PaneID != paneID {
				continue
			}
			// Coalesce bursty output events before capturing.
			for draining := true; draining; {
				select {
				case next := <-evCh:
					if next.PaneID == paneID && next.Type == "pane.closed" {
						ev = next
						draining = false
					}
				default:
					draining = false
				}
			}
			if done, err := emitDelta(); done || err != nil {
				return err
			}
		case <-ticker.C:
			if done, err := emitDelta(); done || err != nil {
				return err
			}
		}
	}
}

// diffAppendedLines computes the newly appended/updated tail between prev and cur
// terminal screen snapshots by finding the longest suffix of prev that matches a
// prefix of cur (handling scrolling and in-place last-line updates).
func diffAppendedLines(prev, cur []string) string {
	if len(cur) == 0 {
		return ""
	}
	if len(prev) == 0 {
		return strings.Join(cur, "\n")
	}
	// Fast path: identical prefix (non-scrolling append or last-line overwrite).
	common := 0
	for common < len(prev) && common < len(cur) && prev[common] == cur[common] {
		common++
	}
	if common == len(prev) {
		if common == len(cur) {
			return ""
		}
		return strings.Join(cur[common:], "\n")
	}
	// If only the very last line of prev changed plus new lines appended.
	if common == len(prev)-1 && len(cur) >= len(prev) {
		return strings.Join(cur[common:], "\n")
	}
	// Scrolling case: find longest suffix of prev matching a prefix of cur.
	maxOverlap := min(len(prev), len(cur))
	for overlap := maxOverlap; overlap > 0; overlap-- {
		match := true
		pStart := len(prev) - overlap
		for i := 0; i < overlap; i++ {
			if prev[pStart+i] != cur[i] {
				match = false
				break
			}
		}
		if match {
			if overlap >= len(cur) {
				return ""
			}
			return strings.Join(cur[overlap:], "\n")
		}
	}
	// Scrolling + partial last-line completion: ignore the potentially mutated
	// trailing line of prev and match suffixes of prev[:len(prev)-1] against cur.
	if len(prev) >= 2 {
		prevPrefix := prev[:len(prev)-1]
		maxOverlap2 := min(len(prevPrefix), len(cur))
		for overlap := maxOverlap2; overlap > 0; overlap-- {
			match := true
			pStart := len(prevPrefix) - overlap
			for i := 0; i < overlap; i++ {
				if prevPrefix[pStart+i] != cur[i] {
					match = false
					break
				}
			}
			if match {
				if overlap >= len(cur) {
					return ""
				}
				return strings.Join(cur[overlap:], "\n")
			}
		}
	}
	return strings.Join(cur, "\n")
}

func intToStr(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
