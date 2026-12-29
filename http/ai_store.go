package http

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// The copilot's server-side state: the conversations and the shared memory the
// agent keeps between them. Both are plain files under AIDir (default
// ./logdy-ai):
//
//	AIDir/sessions/<id>.json   one conversation per file (the transcript is the state)
//	AIDir/memory.json          the shared notes ({points, updatedAt})
//
// The endpoints that read or write them need the UI password, like the rest of
// the copilot's endpoints, and each half has its own switch: --ai-sessions and
// --ai-memory turn them off.
const (
	aiStoreDefaultDir    = "logdy-ai"
	aiMaxSessions        = 30
	aiMaxSessionMessages = 400
	aiMaxSessionBytes    = 8 << 20
)

// aiStoreMu serializes every file access: the store is tiny and a handful of
// requests touch it, so one package-wide lock is simpler than a per-file one.
var aiStoreMu sync.Mutex

var aiSessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

type aiStore struct {
	dir string
}

func aiStoreFor(config *Config) aiStore {
	dir := strings.TrimSpace(config.AIDir)
	if dir == "" {
		dir = aiStoreDefaultDir
	}
	return aiStore{dir: dir}
}

func (s aiStore) sessionsDir() string { return filepath.Join(s.dir, "sessions") }
func (s aiStore) memoryFile() string  { return filepath.Join(s.dir, "memory.json") }

// aiSession is one conversation as the server keeps it: the same shape the
// browser sends, because the transcript is the state (the server never
// interprets the messages).
type aiSession struct {
	ID        string            `json:"id"`
	Title     string            `json:"title"`
	Messages  []json.RawMessage `json:"messages"`
	CreatedAt int64             `json:"createdAt"`
	UpdatedAt int64             `json:"updatedAt"`
	Archived  bool              `json:"archived,omitempty"`
}

// aiValidateSession holds the bounds a stored conversation must fit.
func aiValidateSession(session *aiSession) error {
	if !aiSessionIDPattern.MatchString(session.ID) {
		return fmt.Errorf("invalid session id")
	}
	if len(session.Messages) > aiMaxSessionMessages {
		return fmt.Errorf("the conversation has %d messages (max %d)", len(session.Messages), aiMaxSessionMessages)
	}
	if session.Messages == nil {
		session.Messages = []json.RawMessage{}
	}
	raw, err := json.Marshal(session)
	if err != nil {
		return err
	}
	if len(raw) > aiMaxSessionBytes {
		return fmt.Errorf("the conversation is %d bytes (max %d)", len(raw), aiMaxSessionBytes)
	}
	return nil
}

// aiWriteFileAtomic replaces path with raw: the reader never sees a half
// conversation, even if the process dies mid-write.
func aiWriteFileAtomic(path string, raw []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(name)
	}
	if _, err := tmp.Write(raw); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Chmod(name, 0o600); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

func (s aiStore) writeSession(session aiSession) error {
	aiStoreMu.Lock()
	defer aiStoreMu.Unlock()
	return s.writeSessionLocked(session)
}

func (s aiStore) writeSessionLocked(session aiSession) error {
	if err := aiValidateSession(&session); err != nil {
		return err
	}
	path := filepath.Join(s.sessionsDir(), session.ID+".json")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		entries, err := os.ReadDir(s.sessionsDir())
		if err == nil {
			count := 0
			for _, entry := range entries {
				if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".json") {
					count++
				}
			}
			if count >= aiMaxSessions {
				return fmt.Errorf("there are already %d conversations (max %d) — delete one first", count, aiMaxSessions)
			}
		}
	}
	raw, err := json.Marshal(session)
	if err != nil {
		return err
	}
	return aiWriteFileAtomic(path, raw)
}

// listSessions reads every conversation, newest update first.
func (s aiStore) listSessions() ([]aiSession, error) {
	aiStoreMu.Lock()
	defer aiStoreMu.Unlock()
	entries, err := os.ReadDir(s.sessionsDir())
	if err != nil {
		if os.IsNotExist(err) {
			return []aiSession{}, nil
		}
		return nil, err
	}
	out := make([]aiSession, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(s.sessionsDir(), entry.Name()))
		if err != nil {
			continue
		}
		var session aiSession
		if json.Unmarshal(raw, &session) != nil {
			continue
		}
		if session.ID == "" {
			session.ID = strings.TrimSuffix(entry.Name(), ".json")
		}
		if session.Messages == nil {
			session.Messages = []json.RawMessage{}
		}
		out = append(out, session)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt != out[j].UpdatedAt {
			return out[i].UpdatedAt > out[j].UpdatedAt
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (s aiStore) readSession(id string) (aiSession, bool, error) {
	if !aiSessionIDPattern.MatchString(id) {
		return aiSession{}, false, fmt.Errorf("invalid session id")
	}
	aiStoreMu.Lock()
	defer aiStoreMu.Unlock()
	raw, err := os.ReadFile(filepath.Join(s.sessionsDir(), id+".json"))
	if err != nil {
		if os.IsNotExist(err) {
			return aiSession{}, false, nil
		}
		return aiSession{}, false, err
	}
	var session aiSession
	if err := json.Unmarshal(raw, &session); err != nil {
		return aiSession{}, false, err
	}
	if session.ID == "" {
		session.ID = id
	}
	if session.Messages == nil {
		session.Messages = []json.RawMessage{}
	}
	return session, true, nil
}

func (s aiStore) deleteSession(id string) (bool, error) {
	if !aiSessionIDPattern.MatchString(id) {
		return false, fmt.Errorf("invalid session id")
	}
	aiStoreMu.Lock()
	defer aiStoreMu.Unlock()
	err := os.Remove(filepath.Join(s.sessionsDir(), id+".json"))
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// --- the shared memory -------------------------------------------------------

const (
	aiMemoryMaxPoints = 20
	aiMemoryMaxBytes  = 16 << 10
)

// aiMemory is the shared notes list the agent keeps across conversations. The
// user sees and edits the same list (api/ai/memory).
type aiMemory struct {
	Points    []string `json:"points"`
	UpdatedAt int64    `json:"updatedAt"`
}

// aiMemoryText renders the points as the bullet list shown to the model and
// the user.
func aiMemoryText(points []string) string {
	if len(points) == 0 {
		return ""
	}
	var b strings.Builder
	for _, point := range points {
		b.WriteString("- ")
		b.WriteString(point)
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}

// aiMemoryParse reads a bullet-list text into points: one point per non-empty
// line, a leading bullet marker dropped.
func aiMemoryParse(content string) []string {
	points := []string{}
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		for _, marker := range []string{"- ", "* ", "• "} {
			if strings.HasPrefix(line, marker) {
				line = strings.TrimSpace(line[len(marker):])
				break
			}
		}
		if line == "" || line == "-" || line == "*" || line == "•" {
			continue
		}
		points = append(points, line)
	}
	return points
}

// aiMemoryCheck enforces the budget: at most 20 points and 16 KiB of rendered
// text.
func aiMemoryCheck(points []string) error {
	if len(points) > aiMemoryMaxPoints {
		return fmt.Errorf("the memory has %d points (max %d) — consolidate it first", len(points), aiMemoryMaxPoints)
	}
	for _, point := range points {
		if strings.TrimSpace(point) == "" {
			return fmt.Errorf("a memory point is empty")
		}
	}
	if text := aiMemoryText(points); len(text) > aiMemoryMaxBytes {
		return fmt.Errorf("the memory is %d bytes (max %d)", len(text), aiMemoryMaxBytes)
	}
	return nil
}

func (s aiStore) readMemory() aiMemory {
	aiStoreMu.Lock()
	defer aiStoreMu.Unlock()
	return s.readMemoryLocked()
}

func (s aiStore) readMemoryLocked() aiMemory {
	raw, err := os.ReadFile(s.memoryFile())
	if err != nil {
		return aiMemory{Points: []string{}}
	}
	var memory aiMemory
	if json.Unmarshal(raw, &memory) != nil {
		return aiMemory{Points: []string{}}
	}
	if memory.Points == nil {
		memory.Points = []string{}
	}
	return memory
}

func (s aiStore) writeMemory(points []string) (aiMemory, error) {
	aiStoreMu.Lock()
	defer aiStoreMu.Unlock()
	return s.writeMemoryLocked(points)
}

func (s aiStore) writeMemoryLocked(points []string) (aiMemory, error) {
	if points == nil {
		points = []string{}
	}
	if err := aiMemoryCheck(points); err != nil {
		return aiMemory{}, err
	}
	memory := aiMemory{Points: points, UpdatedAt: time.Now().UnixMilli()}
	raw, err := json.Marshal(memory)
	if err != nil {
		return aiMemory{}, err
	}
	if err := aiWriteFileAtomic(s.memoryFile(), raw); err != nil {
		return aiMemory{}, err
	}
	return memory, nil
}

// applyMemory validates and stores a memory update: replace rewrites the
// list, append adds the points to it.
func (s aiStore) applyMemory(mode, content string) (aiMemory, error) {
	aiStoreMu.Lock()
	defer aiStoreMu.Unlock()
	points := aiMemoryParse(content)
	switch mode {
	case "replace":
	case "append":
		points = append(s.readMemoryLocked().Points, points...)
	default:
		return aiMemory{}, fmt.Errorf(`mode must be "replace" or "append"`)
	}
	return s.writeMemoryLocked(points)
}

func aiWriteJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}
