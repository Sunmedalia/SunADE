package inbox

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	DefaultMaxMessages = 300
	maxBodyBytes       = 4096
	maxTitleBytes      = 160
)

// Message represents one entry in Dodo's shared multi-harness inbox.
// It may originate from a high-signal hook event (PermissionRequest, Stop,
// Error, Notification) or an explicit inter-harness message (`dodo inbox send`
// / native Inbox tool).
type Message struct {
	ID          uint64           `json:"id"`
	Timestamp   time.Time        `json:"timestamp"`
	WorkspaceID int              `json:"workspaceId,omitempty"`
	Workspace   string           `json:"workspace,omitempty"`
	PaneID      int              `json:"paneId,omitempty"`
	From        string           `json:"from"`
	To          string           `json:"to,omitempty"` // "" or "*" = broadcast; otherwise recipient name (e.g. "claude", "codex", "dodo", "human", "%3")
	Kind        string           `json:"kind"`         // "hook" | "message" | "permission" | "error" | "done"
	Event       string           `json:"event,omitempty"`
	Title       string           `json:"title,omitempty"`
	Body        string           `json:"body,omitempty"`
	FilePath    string           `json:"filePath,omitempty"`
	ReadBy      map[string]int64 `json:"readBy,omitempty"` // reader -> unix ms
}

// IsBroadcast reports whether msg is addressed to everyone.
func (m Message) IsBroadcast() bool {
	to := NormalizeRecipient(m.To)
	return to == "" || to == "*" || to == "all"
}

// MatchesRecipient reports whether msg is visible to recipient (broadcast or direct match).
func (m Message) MatchesRecipient(recipient string) bool {
	want := NormalizeRecipient(recipient)
	if want == "" || want == "*" || want == "all" {
		return true
	}
	if m.IsBroadcast() {
		return true
	}
	return NormalizeRecipient(m.To) == want
}

// IsDirectTo reports whether msg is explicitly addressed to recipient (not broadcast).
func (m Message) IsDirectTo(recipient string) bool {
	want := NormalizeRecipient(recipient)
	if want == "" || m.IsBroadcast() {
		return false
	}
	return NormalizeRecipient(m.To) == want
}

// IsReadBy reports whether reader has acknowledged msg.
func (m Message) IsReadBy(reader string) bool {
	r := NormalizeRecipient(reader)
	if r == "" || len(m.ReadBy) == 0 {
		return false
	}
	_, ok := m.ReadBy[r]
	return ok
}

// Summary returns a single concise display line for toasts and list rows.
func (m Message) Summary() string {
	if s := strings.TrimSpace(m.Title); s != "" {
		return s
	}
	if s := strings.TrimSpace(m.Body); s != "" {
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = s[:nl]
		}
		return strings.TrimSpace(s)
	}
	if s := strings.TrimSpace(m.Event); s != "" {
		return s
	}
	return m.Kind
}

// Filter narrows inbox messages returned by Store.List.
type Filter struct {
	WorkspaceID int    // >0 filters to this workspace (0 = all workspaces)
	SinceID     uint64 // only messages with ID > SinceID
	To          string // if set, matches broadcast + messages addressed to To
	DirectTo    string // if set, matches ONLY messages explicitly addressed to DirectTo (not broadcast)
	From        string // optional exact sender filter (case-insensitive)
	Kind        string // optional exact kind filter
	UnreadFor   string // if set, excludes messages already acknowledged by this reader
	Limit       int    // >0 caps result to the most recent N matching messages
}

// Store is a thread-safe, bounded, JSONL-backed multi-reader inbox.
type Store struct {
	mu          sync.RWMutex
	path        string
	maxMsgs     int
	nextID      uint64
	msgs        []Message
	lastSize    int64
	lastModTime time.Time
	lastInfo    os.FileInfo
}

// NormalizeRecipient canonicalizes a harness/reader identifier (strips leading "@" and lowercases).
func NormalizeRecipient(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "@")
	return strings.ToLower(strings.TrimSpace(s))
}

// DefaultPath returns the persistent JSONL inbox path for a project root
// outside the repository working tree so git status stays clean.
func DefaultPath(configDir, projectRoot string) string {
	base := strings.TrimSpace(configDir)
	if base == "" {
		ucd, err := os.UserConfigDir()
		if err != nil || ucd == "" {
			ucd = os.TempDir()
		}
		base = filepath.Join(ucd, "dodo")
	}
	cleanRoot := filepath.Clean(strings.TrimSpace(projectRoot))
	if abs, err := filepath.Abs(cleanRoot); err == nil {
		cleanRoot = abs
	}
	sum := sha256.Sum256([]byte(cleanRoot))
	key := hex.EncodeToString(sum[:8])
	return filepath.Join(base, "inbox", key+".jsonl")
}

// Open creates or loads an Inbox Store backed by path. If path is empty,
// the store operates purely in memory.
func Open(path string, maxMsgs int) (*Store, error) {
	if maxMsgs <= 0 {
		maxMsgs = DefaultMaxMessages
	}
	s := &Store{
		path:    strings.TrimSpace(path),
		maxMsgs: maxMsgs,
	}
	if s.path != "" {
		if err := s.withFileLockLocked(func() error {
			return s.reloadLocked()
		}); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *Store) withFileLockLocked(fn func() error) error {
	if s.path == "" {
		return fn()
	}
	unlock, err := acquireFileLock(s.path)
	if err != nil {
		return err
	}
	defer unlock()
	return fn()
}

func (s *Store) reloadLocked() error {
	if seq := s.readSeqLocked(); seq > s.nextID {
		s.nextID = seq
	}
	err := s.loadLocked()
	if errors.Is(err, os.ErrNotExist) {
		s.msgs = nil
		s.lastSize = 0
		s.lastModTime = time.Time{}
		s.lastInfo = nil
		return nil
	}
	return err
}

func (s *Store) syncIfDiskChanged() {
	if s == nil || s.path == "" {
		return
	}
	info, err := os.Stat(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.mu.RLock()
			empty := len(s.msgs) == 0 && s.lastInfo == nil
			s.mu.RUnlock()
			if empty {
				return
			}
		} else {
			return
		}
	} else {
		s.mu.RLock()
		unchanged := s.lastInfo != nil &&
			info.Size() == s.lastSize &&
			info.ModTime().Equal(s.lastModTime) &&
			os.SameFile(info, s.lastInfo)
		s.mu.RUnlock()
		if unchanged {
			return
		}
	}
	s.mu.Lock()
	_ = s.withFileLockLocked(func() error {
		return s.reloadLocked()
	})
	s.mu.Unlock()
}

// Path returns the backing JSONL file path (or "" for in-memory stores).
func (s *Store) Path() string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.path
}

// Post appends a message to the inbox, enforces retention bounds, and persists to disk.
func (s *Store) Post(msg Message) (Message, error) {
	if s == nil {
		return Message{}, errors.New("inbox store is nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var saved Message
	err := s.withFileLockLocked(func() error {
		if s.path != "" {
			if err := s.reloadLocked(); err != nil {
				return err
			}
		}
		nextID := s.nextID + 1
		msg.ID = nextID
		if msg.Timestamp.IsZero() {
			msg.Timestamp = time.Now().UTC()
		}
		msg.From = strings.TrimSpace(msg.From)
		if msg.From == "" {
			msg.From = "unknown"
		}
		msg.To = NormalizeRecipient(msg.To)
		if msg.To == "" || msg.To == "all" {
			msg.To = "*"
		}
		msg.Kind = strings.ToLower(strings.TrimSpace(msg.Kind))
		if msg.Kind == "" {
			msg.Kind = "message"
		}
		msg.Title = truncateUTF8(strings.TrimSpace(msg.Title), maxTitleBytes)
		msg.Body = truncateUTF8(strings.TrimSpace(msg.Body), maxBodyBytes)
		msg.FilePath = strings.TrimSpace(msg.FilePath)
		msg.Event = strings.TrimSpace(msg.Event)
		if msg.ReadBy == nil {
			msg.ReadBy = map[string]int64{}
		}
		// Mark the sender as having already read their own message.
		if sender := NormalizeRecipient(msg.From); sender != "" {
			msg.ReadBy[sender] = msg.Timestamp.UnixMilli()
		}

		candidate := append(append([]Message(nil), s.msgs...), cloneMessage(msg))
		trimmed := false
		if len(candidate) > s.maxMsgs {
			candidate = append([]Message(nil), candidate[len(candidate)-s.maxMsgs:]...)
			trimmed = true
		}

		if s.path != "" {
			if trimmed {
				if err := s.rewriteMsgsLocked(candidate); err != nil {
					return err
				}
			} else {
				if err := s.appendFileLocked(msg); err != nil {
					return err
				}
			}
			if err := s.writeSeqLocked(nextID); err != nil {
				return err
			}
		}
		s.nextID = nextID
		s.msgs = candidate
		if s.path != "" {
			s.recordDiskStatLocked()
		}
		saved = cloneMessage(msg)
		return nil
	})
	return saved, err
}

// List returns matching messages in chronological (ascending ID) order.
func (s *Store) List(f Filter) []Message {
	if s == nil {
		return nil
	}
	s.syncIfDiskChanged()
	s.mu.RLock()
	defer s.mu.RUnlock()

	fromWant := NormalizeRecipient(f.From)
	kindWant := strings.ToLower(strings.TrimSpace(f.Kind))
	unreadFor := NormalizeRecipient(f.UnreadFor)

	out := make([]Message, 0, len(s.msgs))
	for _, m := range s.msgs {
		if f.WorkspaceID > 0 && m.WorkspaceID > 0 && m.WorkspaceID != f.WorkspaceID {
			continue
		}
		if f.SinceID > 0 && m.ID <= f.SinceID {
			continue
		}
		if f.DirectTo != "" && !m.IsDirectTo(f.DirectTo) {
			continue
		}
		if f.To != "" && !m.MatchesRecipient(f.To) {
			continue
		}
		if fromWant != "" && NormalizeRecipient(m.From) != fromWant {
			continue
		}
		if kindWant != "" && m.Kind != kindWant {
			continue
		}
		if unreadFor != "" && m.IsReadBy(unreadFor) {
			continue
		}
		out = append(out, cloneMessage(m))
	}
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[len(out)-f.Limit:]
	}
	return out
}

// Ack marks matching messages as read by reader. If ids is non-empty, only
// those message IDs are marked (and every ID must be > 0); otherwise all
// messages with ID <= upToID (or all messages if upToID == 0) are marked.
func (s *Store) Ack(reader string, upToID uint64, ids []uint64) (int, error) {
	if s == nil {
		return 0, nil
	}
	r := NormalizeRecipient(reader)
	if r == "" {
		r = "human"
	}
	hasExplicitIDs := len(ids) > 0
	idSet := make(map[uint64]bool, len(ids))
	for _, id := range ids {
		if id == 0 {
			return 0, errors.New("invalid message id 0: message IDs must be >= 1")
		}
		idSet[id] = true
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	marked := 0
	err := s.withFileLockLocked(func() error {
		if s.path != "" {
			if err := s.reloadLocked(); err != nil {
				return err
			}
		}
		now := time.Now().UnixMilli()
		candidate := make([]Message, len(s.msgs))
		for i, orig := range s.msgs {
			m := cloneMessage(orig)
			match := true
			if hasExplicitIDs {
				match = idSet[m.ID]
			} else if upToID > 0 && m.ID > upToID {
				match = false
			}
			if match {
				if m.ReadBy == nil {
					m.ReadBy = map[string]int64{}
				}
				if _, already := m.ReadBy[r]; !already {
					m.ReadBy[r] = now
					marked++
				}
			}
			candidate[i] = m
		}
		if marked > 0 && s.path != "" {
			if err := s.rewriteMsgsLocked(candidate); err != nil {
				marked = 0
				return err
			}
		}
		if marked > 0 {
			s.msgs = candidate
			if s.path != "" {
				s.recordDiskStatLocked()
			}
		}
		return nil
	})
	return marked, err
}

// UnreadCount returns the count of unread messages visible to reader.
// If workspaceID > 0, only messages for that workspace (or global workspaceID==0) are counted.
func (s *Store) UnreadCount(reader string, workspaceID int) int {
	if s == nil {
		return 0
	}
	s.syncIfDiskChanged()
	r := NormalizeRecipient(reader)
	if r == "" {
		r = "human"
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	count := 0
	for _, m := range s.msgs {
		if workspaceID > 0 && m.WorkspaceID > 0 && m.WorkspaceID != workspaceID {
			continue
		}
		if r != "human" && !m.MatchesRecipient(r) {
			continue
		}
		if !m.IsReadBy(r) {
			count++
		}
	}
	return count
}

// LatestNotice returns the highest-ID message in the inbox (and its ID),
// used by the TUI to pop bottom-bar toasts once per incoming message.
func (s *Store) LatestNotice() (uint64, *Message) {
	if s == nil {
		return 0, nil
	}
	s.syncIfDiskChanged()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.msgs) == 0 {
		return 0, nil
	}
	last := cloneMessage(s.msgs[len(s.msgs)-1])
	return last.ID, &last
}

// Clear removes all messages (or only those matching workspaceID when > 0).
func (s *Store) Clear(workspaceID int) (int, error) {
	if s == nil {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	removed := 0
	err := s.withFileLockLocked(func() error {
		if s.path != "" {
			if err := s.reloadLocked(); err != nil {
				return err
			}
		}
		var kept []Message
		if workspaceID <= 0 {
			removed = len(s.msgs)
			kept = nil
		} else {
			kept = make([]Message, 0, len(s.msgs))
			for _, m := range s.msgs {
				if m.WorkspaceID == workspaceID {
					removed++
					continue
				}
				kept = append(kept, m)
			}
		}
		if removed > 0 && s.path != "" {
			// Persist the allocated high-water mark before rewriting so clearing
			// all messages (or clearing a workspace holding the highest ID) never
			// causes reopened stores to reuse IDs and break --since cursors.
			if s.nextID > 0 {
				if err := s.writeSeqLocked(s.nextID); err != nil {
					removed = 0
					return err
				}
			}
			if err := s.rewriteMsgsLocked(kept); err != nil {
				removed = 0
				return err
			}
		}
		if removed > 0 {
			s.msgs = kept
			if s.path != "" {
				s.recordDiskStatLocked()
			}
		}
		return nil
	})
	return removed, err
}

func (s *Store) loadLocked() error {
	f, err := os.Open(s.path)
	if err != nil {
		return err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 16*1024), 512*1024)
	var loaded []Message
	var maxID uint64
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var m Message
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			continue
		}
		if m.ID > maxID {
			maxID = m.ID
		}
		loaded = append(loaded, m)
	}
	if len(loaded) > s.maxMsgs {
		loaded = loaded[len(loaded)-s.maxMsgs:]
	}
	s.msgs = loaded
	if maxID > s.nextID {
		s.nextID = maxID
	}
	s.recordDiskStatLocked()
	return sc.Err()
}

func (s *Store) recordDiskStatLocked() {
	if s.path == "" {
		return
	}
	if info, err := os.Stat(s.path); err == nil {
		s.lastSize = info.Size()
		s.lastModTime = info.ModTime()
		s.lastInfo = info
	}
}

func (s *Store) seqPath() string {
	if s.path == "" {
		return ""
	}
	return s.path + ".seq"
}

func (s *Store) readSeqLocked() uint64 {
	p := s.seqPath()
	if p == "" {
		return 0
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return 0
	}
	n, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func (s *Store) writeSeqLocked(id uint64) error {
	p := s.seqPath()
	if p == "" || id == 0 {
		return nil
	}
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".dodo-inbox-seq-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.WriteString(strconv.FormatUint(id, 10) + "\n"); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, p)
}

func (s *Store) appendFileLocked(msg Message) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(raw)
	return err
}

func (s *Store) rewriteMsgsLocked(msgs []Message) error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".dodo-inbox-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	bw := bufio.NewWriter(tmp)
	for _, m := range msgs {
		raw, err := json.Marshal(m)
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
			return err
		}
		if _, err := bw.Write(raw); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
			return err
		}
		if err := bw.WriteByte('\n'); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
			return err
		}
	}
	if err := bw.Flush(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, s.path)
}

func cloneMessage(m Message) Message {
	if len(m.ReadBy) > 0 {
		cp := make(map[string]int64, len(m.ReadBy))
		for k, v := range m.ReadBy {
			cp[k] = v
		}
		m.ReadBy = cp
	}
	return m
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := strings.ToValidUTF8(s[:maxBytes], "")
	return cut + "…"
}

// FormatDirectContext formats unread messages addressed to a harness as a
// concise, clearly delimited context block safe to inject via hook output.
func FormatDirectContext(agent string, msgs []Message) string {
	if len(msgs) == 0 {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "[Dodo Inbox — %d unread message(s) for @%s]\n", len(msgs), NormalizeRecipient(agent))
	for _, m := range msgs {
		ts := m.Timestamp.Local().Format("15:04:05")
		paneTag := ""
		if m.PaneID > 0 {
			paneTag = fmt.Sprintf(" %%%d", m.PaneID)
		}
		fmt.Fprintf(&sb, "- #%d [%s] from=%s%s kind=%s: %s", m.ID, ts, m.From, paneTag, m.Kind, m.Summary())
		if m.Body != "" && m.Body != m.Title {
			body := strings.ReplaceAll(strings.TrimSpace(m.Body), "\n", " ")
			if len(body) > 200 {
				body = truncateUTF8(body, 200)
			}
			fmt.Fprintf(&sb, " — %s", body)
		}
		sb.WriteByte('\n')
	}
	sb.WriteString("Use `dodo inbox list` / `dodo inbox ack` / `dodo inbox send` to interact with the shared inbox.")
	return sb.String()
}
