// Package mcptoken stores issued MCP bearer tokens as SHA-256 hashes.
package mcptoken

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	tokenPrefix   = "ghetc_"
	tokenBytes    = 32
	maxNameRunes  = 100
	displayPrefix = 12
)

type Record struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Prefix    string    `json:"prefix"`
	Hash      string    `json:"hash"`
	CreatedAt time.Time `json:"created_at"`
}

type fileData struct {
	Version int      `json:"version"`
	Tokens  []Record `json:"tokens"`
}

// Store persists issued token hashes in a JSON file and validates bearer
// tokens in memory.
type Store struct {
	mu      sync.RWMutex
	path    string
	records []Record
	byHash  map[string]Record
	byID    map[string]Record
}

// Open loads the token file at path, creating an empty store when the file
// does not exist yet.
func Open(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("token store path is required")
	}
	s := &Store{
		path:   path,
		byHash: make(map[string]Record),
		byID:   make(map[string]Record),
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, fmt.Errorf("read token store: %w", err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return s, nil
	}
	var saved fileData
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, fmt.Errorf("decode token store: %w", err)
	}
	if saved.Version != 1 {
		return nil, fmt.Errorf("unsupported token store version %d", saved.Version)
	}
	for _, rec := range saved.Tokens {
		if rec.ID == "" || rec.Hash == "" {
			return nil, fmt.Errorf("token store contains an incomplete record")
		}
		if _, dup := s.byID[rec.ID]; dup {
			return nil, fmt.Errorf("token store contains duplicate token ID")
		}
		if _, dup := s.byHash[rec.Hash]; dup {
			return nil, fmt.Errorf("token store contains duplicate token hash")
		}
		s.records = append(s.records, rec)
		s.byID[rec.ID] = rec
		s.byHash[rec.Hash] = rec
	}
	return s, nil
}

// Issue creates a new random bearer token, persists only its hash, and
// returns the plaintext token once.
func (s *Store) Issue(name string) (string, Record, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > maxNameRunes {
		return "", Record{}, fmt.Errorf("token name must be 1 to %d characters", maxNameRunes)
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", Record{}, fmt.Errorf("token name contains a control character")
		}
	}
	var raw [tokenBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", Record{}, fmt.Errorf("generate token: %w", err)
	}
	token := tokenPrefix + base64.RawURLEncoding.EncodeToString(raw[:])
	idBytes := make([]byte, 12)
	if _, err := rand.Read(idBytes); err != nil {
		return "", Record{}, fmt.Errorf("generate token id: %w", err)
	}
	id := hex.EncodeToString(idBytes)
	prefixLen := displayPrefix
	if prefixLen > len(token) {
		prefixLen = len(token)
	}
	rec := Record{
		ID:        id,
		Name:      name,
		Prefix:    token[:prefixLen],
		Hash:      hashToken(token),
		CreatedAt: time.Now().UTC().Truncate(time.Second),
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.records = append(s.records, rec)
	s.byID[rec.ID] = rec
	s.byHash[rec.Hash] = rec
	if err := s.saveLocked(); err != nil {
		delete(s.byID, rec.ID)
		delete(s.byHash, rec.Hash)
		s.records = s.records[:len(s.records)-1]
		return "", Record{}, err
	}
	return token, rec, nil
}

// Valid reports whether token matches an issued token.
func (s *Store) Valid(token string) bool {
	token = strings.TrimSpace(token)
	if token == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.byHash[hashToken(token)]
	return ok
}

// List returns issued token records in creation order.
func (s *Store) List() []Record {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]Record(nil), s.records...)
}

// Revoke removes a token by ID and reports whether it existed.
func (s *Store) Revoke(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.byID[id]
	if !ok {
		return false, nil
	}
	idx := -1
	for i, r := range s.records {
		if r.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false, nil
	}
	s.records = append(s.records[:idx], s.records[idx+1:]...)
	delete(s.byID, id)
	delete(s.byHash, rec.Hash)
	if err := s.saveLocked(); err != nil {
		s.records = append(s.records, Record{})
		copy(s.records[idx+1:], s.records[idx:])
		s.records[idx] = rec
		s.byID[id] = rec
		s.byHash[rec.Hash] = rec
		return false, err
	}
	return true, nil
}

func (s *Store) saveLocked() error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create token store dir: %w", err)
	}
	data, err := json.MarshalIndent(fileData{Version: 1, Tokens: s.records}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode token store: %w", err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".mcp_tokens-*.tmp")
	if err != nil {
		return fmt.Errorf("create token store temp file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("set token store permissions: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write token store: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync token store: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close token store: %w", err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		return fmt.Errorf("replace token store: %w", err)
	}
	return nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
