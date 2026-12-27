package gitproxy

import (
	"fmt"
	"strconv"
	"strings"
)

type RefUpdate struct {
	OldOID string `json:"old_oid"`
	NewOID string `json:"new_oid"`
	Ref    string `json:"ref"`
	Force  bool   `json:"force,omitempty"`
}

// ParseRefUpdates parses the pkt-line reference update commands at the start of
// a git-receive-pack request. Remaining bytes (usually a packfile) are ignored.
func ParseRefUpdates(body []byte) ([]RefUpdate, error) {
	var updates []RefUpdate
	offset := 0
	first := true
	for offset < len(body) {
		if len(body)-offset < 4 {
			return nil, fmt.Errorf("truncated pkt-line header")
		}
		length64, err := strconv.ParseUint(string(body[offset:offset+4]), 16, 16)
		if err != nil {
			return nil, fmt.Errorf("invalid pkt-line length")
		}
		offset += 4
		length := int(length64)
		if length == 0 {
			break
		}
		if length < 4 {
			return nil, fmt.Errorf("invalid pkt-line length %d", length)
		}
		dataLen := length - 4
		if dataLen > len(body)-offset {
			return nil, fmt.Errorf("truncated pkt-line")
		}
		lineBytes := body[offset : offset+dataLen]
		offset += dataLen

		line := string(lineBytes)
		var capabilities string
		if first {
			if before, after, ok := strings.Cut(line, "\x00"); ok {
				line = before
				capabilities = strings.TrimRight(after, "\r\n")
			}
			first = false
		}
		line = strings.TrimRight(line, "\r\n")
		fields := strings.Fields(line)
		if len(fields) != 3 {
			return nil, fmt.Errorf("invalid ref update command")
		}
		oldOID, newOID, ref := fields[0], fields[1], fields[2]
		if !validOID(oldOID) || !validOID(newOID) {
			return nil, fmt.Errorf("invalid object id in ref update command")
		}
		if !validRefName(ref) {
			return nil, fmt.Errorf("invalid ref name in ref update command")
		}
		updates = append(updates, RefUpdate{
			OldOID: oldOID,
			NewOID: newOID,
			Ref:    ref,
			Force:  hasCapability(capabilities, "force") || hasCapability(capabilities, "force-push"),
		})
	}
	if len(updates) == 0 {
		return nil, fmt.Errorf("no ref update commands")
	}
	return updates, nil
}

func validOID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'f', r >= 'A' && r <= 'F':
		default:
			return false
		}
	}
	return true
}

func isZeroOID(s string) bool {
	if !validOID(s) {
		return false
	}
	for _, r := range s {
		if r != '0' {
			return false
		}
	}
	return true
}

func validRefName(ref string) bool {
	if !strings.HasPrefix(ref, "refs/") || len(ref) > 255 {
		return false
	}
	if strings.HasPrefix(ref, "/") || strings.HasSuffix(ref, "/") || strings.HasSuffix(ref, ".") ||
		strings.Contains(ref, "..") || strings.Contains(ref, "//") || strings.Contains(ref, "@{") {
		return false
	}
	for _, r := range ref {
		if r <= 0x20 || r == 0x7f {
			return false
		}
		switch r {
		case '~', '^', ':', '?', '*', '[', '\\':
			return false
		}
	}
	return true
}

func hasCapability(capabilities, name string) bool {
	for _, field := range strings.Fields(capabilities) {
		if field == name {
			return true
		}
	}
	return false
}
