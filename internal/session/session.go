package session

import (
	"encoding/json"
	"sync"
	"time"

	"cyclaw/internal/llm"
)

const MaxHistoryMessages = 50

// Session holds the conversation state for a single chat.
type Session struct {
	mu        sync.Mutex
	ChatID    string     `json:"chat_id"`
	History   []llm.Item `json:"history,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	// Background marks sessions created by background tasks (e.g. scheduled
	// jobs, self-reflection). When archived, background sessions keep their
	// history on disk for reference but are evicted from memory and not
	// reloaded on startup.
	Background bool `json:"background,omitempty"`
	// NoArchive prevents the session from being summarized into a diary
	// entry when rotated. The session is still rotated (history cleared or
	// evicted) but no LLM summarization or diary write occurs. This is
	// used for self-reflection sessions whose output should not feed back
	// into the diary.
	NoArchive bool `json:"no_archive,omitempty"`
}

// AppendHistory adds an item to the session history and trims if needed
// without orphaning leading function_call_output items from their call.
func (s *Session) AppendHistory(item llm.Item) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.History = append(s.History, item)
	if len(s.History) > MaxHistoryMessages {
		start := len(s.History) - MaxHistoryMessages
		for start < len(s.History) && s.History[start].Type == llm.ItemTypeFunctionCallOutput {
			start++
		}
		if start >= len(s.History) {
			s.History = nil
		} else {
			// Copy into a fresh slice so dropped items can be GC'd.
			trimmed := make([]llm.Item, len(s.History)-start)
			copy(trimmed, s.History[start:])
			s.History = trimmed
		}
	}
	s.UpdatedAt = time.Now()
}

// SnapshotHistory returns a shallow copy of the current history slice.
func (s *Session) SnapshotHistory() []llm.Item {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.History) == 0 {
		return nil
	}
	cp := make([]llm.Item, len(s.History))
	copy(cp, s.History)
	return cp
}

// ReplaceHistory replaces the session history safely.
func (s *Session) ReplaceHistory(history []llm.Item) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(history) == 0 {
		s.History = nil
		return
	}
	cp := make([]llm.Item, len(history))
	copy(cp, history)
	s.History = cp
}

// TakeHistory atomically returns a copy of the history and clears it.
func (s *Session) TakeHistory() []llm.Item {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.History) == 0 {
		return nil
	}
	cp := make([]llm.Item, len(s.History))
	copy(cp, s.History)
	s.History = nil
	return cp
}

// ClearHistory clears the session history safely.
func (s *Session) ClearHistory() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.History = nil
}

// SetFlags safely sets Background and NoArchive flags when true.
func (s *Session) SetFlags(background, noArchive bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if background {
		s.Background = true
	}
	if noArchive {
		s.NoArchive = true
	}
}

// Flags returns the current Background and NoArchive flags.
func (s *Session) Flags() (background, noArchive bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.Background, s.NoArchive
}

// IsStale reports whether the session has non-empty history and was last
// updated before cutoff.
func (s *Session) IsStale(cutoff time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return len(s.History) > 0 && s.UpdatedAt.Before(cutoff)
}

// LastUpdated returns the session's UpdatedAt timestamp safely.
func (s *Session) LastUpdated() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.UpdatedAt
}

// marshalSnapshot serializes the session under its mutex and returns its
// ChatID and Background flag to avoid holding Session.mu while acquiring a
// Store mutex.
func (s *Session) marshalSnapshot() (chatID string, background bool, data []byte, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	data, err = json.MarshalIndent(s, "", "  ")
	return s.ChatID, s.Background, data, err
}

// Store defines the interface for session persistence.
type Store interface {
	// Get returns the session for the given chat ID.
	// If no session exists, a new empty one is created and returned.
	Get(chatID string) *Session
	// Save persists the session to the backing store.
	Save(s *Session)
	// Delete removes the session for the given chat ID from the backing store.
	Delete(chatID string)
	// Evict removes the session from the in-memory map but keeps the
	// backing file on disk. This is used for background sessions that should
	// be preserved for reference but not kept in memory.
	Evict(chatID string)
	// Stale returns all sessions with non-empty history whose UpdatedAt
	// is older than the given threshold duration.
	Stale(threshold time.Duration) []*Session
}
