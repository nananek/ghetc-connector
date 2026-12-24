package audit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenLogAndPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "audit.jsonl")
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Log(map[string]any{"type": "test", "value": "hello"}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("audit file mode = %v, want 0600", info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), "\n") != 1 || !strings.Contains(string(data), `"type":"test"`) {
		t.Fatalf("audit content = %q", data)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if err := l.Log(map[string]any{"late": true}); err == nil {
		t.Fatal("Log after Close succeeded")
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRotationAndLimits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	l, err := OpenWithLimits(path, 120, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for i := 0; i < 6; i++ {
		if err := l.Log(map[string]any{"i": i, "pad": strings.Repeat("x", 50)}); err != nil {
			t.Fatal(err)
		}
	}
	files, err := filepath.Glob(path + "*")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 2 || len(files) > 3 {
		t.Fatalf("rotated files = %v", files)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"i":5`) {
		t.Fatalf("current audit file does not contain latest record: %q", data)
	}
	if _, err := OpenWithLimits(path, 0, 1); err == nil {
		t.Fatal("invalid maxBytes accepted")
	}
	if _, err := OpenWithLimits(path, 10, -1); err == nil {
		t.Fatal("invalid maxFiles accepted")
	}
}

func TestNilLoggerIsNoop(t *testing.T) {
	var l *Logger
	if err := l.Log(map[string]any{"a": 1}); err != nil {
		t.Fatalf("nil logger Log = %v", err)
	}
	if err := l.Close(); err != nil {
		t.Fatalf("nil logger Close = %v", err)
	}
}
