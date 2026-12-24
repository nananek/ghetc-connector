package mcptoken

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIssueValidatePersistAndRevoke(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp_tokens.json")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(store.List()) != 0 {
		t.Fatal("new store should be empty")
	}

	token, rec, err := store.Issue("  desktop client  ")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(token, "ghetc_") || len(token) < 40 {
		t.Fatalf("token = %q", token)
	}
	if rec.Name != "desktop client" || rec.ID == "" || rec.Hash == "" || rec.Prefix == "" {
		t.Fatalf("record = %+v", rec)
	}
	if !store.Valid(token) {
		t.Fatal("issued token should be valid")
	}
	if store.Valid("ghetc_wrong") || store.Valid("") {
		t.Fatal("invalid token accepted")
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if strings.Contains(text, token) || strings.Contains(text, strings.TrimPrefix(token, tokenPrefix)) {
		t.Fatal("token file contains plaintext token")
	}
	if !strings.Contains(text, rec.Hash) {
		t.Fatal("token file does not contain hash")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("token file mode = %v, want 0600", info.Mode().Perm())
	}

	reloaded, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.Valid(token) || len(reloaded.List()) != 1 {
		t.Fatal("token did not persist")
	}

	revoked, err := reloaded.Revoke(rec.ID)
	if err != nil || !revoked {
		t.Fatalf("revoke = %v, %v", revoked, err)
	}
	if reloaded.Valid(token) {
		t.Fatal("revoked token is still valid")
	}
	if revoked, err := reloaded.Revoke(rec.ID); err != nil || revoked {
		t.Fatalf("second revoke = %v, %v", revoked, err)
	}

	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.List()) != 0 || again.Valid(token) {
		t.Fatal("revocation was not persisted")
	}
}

func TestIssueRejectsInvalidNameAndCorruptStore(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "tokens.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Issue("  "); err == nil {
		t.Fatal("empty name accepted")
	}
	if _, _, err := store.Issue(strings.Repeat("a", 101)); err == nil {
		t.Fatal("long name accepted")
	}
	if _, _, err := store.Issue("bad\x00name"); err == nil {
		t.Fatal("control character accepted")
	}

	path := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(path, []byte(`{"version":2,"tokens":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil {
		t.Fatal("unsupported version accepted")
	}
}
