// Package audit writes append-only JSON Lines records with size-based
// rotation. It never receives provider or Discord tokens.
package audit

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

const (
	DefaultMaxBytes = 10 * 1024 * 1024
	DefaultMaxFiles = 5
)

type Logger struct {
	mu       sync.Mutex
	path     string
	file     *os.File
	size     int64
	maxBytes int64
	maxFiles int
}

func Open(path string) (*Logger, error) {
	return OpenWithLimits(path, DefaultMaxBytes, DefaultMaxFiles)
}

func OpenWithLimits(path string, maxBytes int64, maxFiles int) (*Logger, error) {
	if maxBytes <= 0 || maxFiles < 0 {
		return nil, fmt.Errorf("invalid audit log limits")
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return &Logger{path: path, file: f, size: info.Size(), maxBytes: maxBytes, maxFiles: maxFiles}, nil
}

func (l *Logger) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}

// Log appends one JSON record as a line. Callers must not pass secrets.
func (l *Logger) Log(v any) error {
	if l == nil {
		return nil
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return fmt.Errorf("audit log is closed")
	}
	if l.size > 0 && l.size+int64(len(data)) > l.maxBytes {
		if err := l.rotateLocked(); err != nil {
			return err
		}
	}
	n, err := l.file.Write(data)
	l.size += int64(n)
	return err
}

func (l *Logger) rotateLocked() error {
	if err := l.file.Close(); err != nil {
		return err
	}
	if l.maxFiles > 0 {
		_ = os.Remove(l.path + "." + fmt.Sprint(l.maxFiles))
		for i := l.maxFiles - 1; i >= 1; i-- {
			from := l.path + "." + fmt.Sprint(i)
			to := l.path + "." + fmt.Sprint(i+1)
			if err := os.Rename(from, to); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		if err := os.Rename(l.path, l.path+".1"); err != nil && !os.IsNotExist(err) {
			return err
		}
	} else if err := os.Remove(l.path); err != nil && !os.IsNotExist(err) {
		return err
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	l.file = f
	l.size = 0
	return nil
}
