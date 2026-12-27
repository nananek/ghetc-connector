package mcpserver

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/nananek/ghetc-connector/internal/approval"
	"github.com/nananek/ghetc-connector/internal/forge"
)

func utf16Units(s string) int {
	n := 0
	for _, r := range s {
		if r < 0x10000 {
			n++
		} else {
			n += 2
		}
	}
	return n
}

func normalizeTitle(field, s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", fmt.Errorf("%s is required", field)
	}
	if utf16Units(s) > 256 {
		return "", fmt.Errorf("%s must be at most 256 characters", field)
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return "", fmt.Errorf("%s must be a single line without control characters", field)
		}
	}
	return s, nil
}

func normalizeMultiline(field, s string, required bool, maxUnits int) (string, error) {
	if required && strings.TrimSpace(s) == "" {
		return "", fmt.Errorf("%s is required", field)
	}
	if utf16Units(s) > maxUnits {
		return "", fmt.Errorf("%s is too long to display in full on the approval card (limit %d characters); shorten it", field, maxUnits)
	}
	for _, r := range s {
		if r == '\n' || r == '\r' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) {
			return "", fmt.Errorf("%s contains a control character", field)
		}
	}
	return s, nil
}

func displayText(s string) string {
	if s == "" {
		return "（空）"
	}
	return s
}

func normalizeTextList(field string, values []string) ([]string, error) {
	if len(values) > 20 {
		return nil, fmt.Errorf("%s accepts at most 20 entries", field)
	}
	out := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" {
			return nil, fmt.Errorf("%s contains an empty value", field)
		}
		if utf16Units(v) > 100 {
			return nil, fmt.Errorf("%s entry is too long", field)
		}
		for _, r := range v {
			if unicode.IsControl(r) {
				return nil, fmt.Errorf("%s contains a control character", field)
			}
		}
		key := strings.ToLower(v)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, v)
	}
	return out, nil
}

func validateGitRef(field, ref string, allowSourcePrefix bool) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", fmt.Errorf("%s is required", field)
	}
	if len(ref) > 255 {
		return "", fmt.Errorf("%s is too long", field)
	}
	if strings.Contains(ref, "..") || strings.Contains(ref, "//") || strings.Contains(ref, "@{") ||
		strings.HasPrefix(ref, "/") || strings.HasSuffix(ref, "/") || strings.HasPrefix(ref, "-") ||
		strings.HasSuffix(ref, ".") || strings.HasPrefix(ref, ".") {
		return "", fmt.Errorf("%s is not a valid git ref", field)
	}
	colons := 0
	for _, r := range ref {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return "", fmt.Errorf("%s contains whitespace or a control character", field)
		}
		switch r {
		case '~', '^', '?', '*', '[', '\\':
			return "", fmt.Errorf("%s contains a character not allowed in a git ref", field)
		case ':':
			colons++
			if !allowSourcePrefix || colons > 1 {
				return "", fmt.Errorf("%s contains an unexpected ':'", field)
			}
		}
	}
	if allowSourcePrefix && colons == 1 {
		owner, branch, _ := strings.Cut(ref, ":")
		if owner == "" || branch == "" {
			return "", fmt.Errorf("%s must use owner:branch form", field)
		}
	}
	return ref, nil
}

var (
	workflowIDRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	inputNameRE    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,63}$`)
	commitSHARegex = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)
)

func normalizeWorkflowID(s string) (string, error) {
	s = strings.TrimSpace(s)
	if !workflowIDRE.MatchString(s) {
		return "", fmt.Errorf("workflow_id must be a workflow file name (for example ci.yml) or numeric ID, without slashes or spaces")
	}
	return s, nil
}

func normalizeCommitID(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if !commitSHARegex.MatchString(s) {
		return "", fmt.Errorf("commit_id must be a 7-64 character hexadecimal commit SHA")
	}
	return s, nil
}

func normalizeWorkflowInputs(inputs map[string]string) (map[string]string, string, error) {
	if len(inputs) == 0 {
		return nil, "", nil
	}
	if len(inputs) > 20 {
		return nil, "", fmt.Errorf("inputs accepts at most 20 entries")
	}
	normalized := make(map[string]string, len(inputs))
	total := 0
	for k, v := range inputs {
		if !inputNameRE.MatchString(k) {
			return nil, "", fmt.Errorf("input name %q is invalid", k)
		}
		if utf16Units(v) > 2000 {
			return nil, "", fmt.Errorf("input %q value is too long", k)
		}
		for _, r := range v {
			if r == '\n' || r == '\r' || r == '\t' {
				continue
			}
			if unicode.IsControl(r) {
				return nil, "", fmt.Errorf("input %q contains a control character", k)
			}
		}
		total += utf16Units(k) + utf16Units(v)
		normalized[k] = v
	}
	if total > 3000 {
		return nil, "", fmt.Errorf("workflow inputs are too large to display in full on the approval card")
	}
	data, err := json.MarshalIndent(normalized, "", "  ")
	if err != nil {
		return nil, "", fmt.Errorf("encode workflow inputs: %w", err)
	}
	return normalized, string(data), nil
}

func normalizeRepoName(field, s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if err := forge.ValidateRepoName(s); err != nil {
		return "", fmt.Errorf("%s is invalid: %w", field, err)
	}
	return s, nil
}

func normalizeOwnerName(field, s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if err := forge.ValidateOwnerName(s); err != nil {
		return "", fmt.Errorf("%s is invalid: %w", field, err)
	}
	return s, nil
}

func validateApprovalFields(fields []approval.Field) error {
	return approval.ValidateRequest(approval.Request{
		Action: "validate", ActionLabel: "validate", Provider: "validate", Repository: "validate", Fields: fields,
	})
}
