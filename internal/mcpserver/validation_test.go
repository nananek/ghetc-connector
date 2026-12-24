package mcpserver

import (
	"strings"
	"testing"
)

func TestNormalizeTitle(t *testing.T) {
	got, err := normalizeTitle("title", "  hello world  ")
	if err != nil || got != "hello world" {
		t.Fatalf("normalizeTitle = %q, %v", got, err)
	}
	for _, tc := range []struct {
		name  string
		value string
	}{
		{"empty", "   "},
		{"newline", "line1\nline2"},
		{"control", "bad\x00title"},
		{"too long ascii", strings.Repeat("a", 257)},
		{"too long astral", strings.Repeat("😀", 129)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := normalizeTitle("title", tc.value); err == nil {
				t.Fatal("invalid title accepted")
			}
		})
	}
}

func TestNormalizeMultiline(t *testing.T) {
	value := "line1\nline2\ttab"
	got, err := normalizeMultiline("body", value, true, 100)
	if err != nil || got != value {
		t.Fatalf("normalizeMultiline = %q, %v", got, err)
	}
	if _, err := normalizeMultiline("body", "   ", true, 100); err == nil {
		t.Fatal("required empty body accepted")
	}
	if _, err := normalizeMultiline("body", "bad\r\x00", false, 100); err == nil {
		t.Fatal("control character accepted")
	}
	if _, err := normalizeMultiline("body", strings.Repeat("x", 101), false, 100); err == nil {
		t.Fatal("too long body accepted")
	}
	if got := displayText(""); got != "（空）" {
		t.Fatalf("displayText(empty) = %q", got)
	}
}

func TestNormalizeTextList(t *testing.T) {
	got, err := normalizeTextList("labels", []string{" bug ", "Bug", "enhancement"})
	if err != nil || len(got) != 2 || got[0] != "bug" || got[1] != "enhancement" {
		t.Fatalf("normalizeTextList = %+v, %v", got, err)
	}
	if got, err := normalizeTextList("labels", []string{}); err != nil || len(got) != 0 {
		t.Fatalf("empty list = %+v, %v", got, err)
	}
	for _, tc := range []struct {
		name   string
		values []string
	}{
		{"empty entry", []string{"bug", "  "}},
		{"control", []string{"bad\x01"}},
		{"too long entry", []string{strings.Repeat("a", 101)}},
		{"too many entries", make([]string, 21)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			values := tc.values
			if tc.name == "too many entries" {
				for i := range values {
					values[i] = "x"
				}
			}
			if _, err := normalizeTextList("labels", values); err == nil {
				t.Fatal("invalid list accepted")
			}
		})
	}
}

func TestValidateGitRef(t *testing.T) {
	valid := []struct {
		ref   string
		allow bool
	}{
		{"main", false},
		{"feature/some-branch", false},
		{"refs/heads/main", false},
		{"owner:branch", true},
	}
	for _, tc := range valid {
		if got, err := validateGitRef("ref", tc.ref, tc.allow); err != nil || got != tc.ref {
			t.Errorf("valid ref %q = %q, %v", tc.ref, got, err)
		}
	}
	invalid := []struct {
		ref   string
		allow bool
	}{
		{"", false},
		{"  ", false},
		{"a..b", false},
		{"a//b", false},
		{"@{1}", false},
		{"/leading", false},
		{"trailing/", false},
		{"-dash", false},
		{".hidden", false},
		{"branch.", false},
		{"has space", false},
		{"tilde~1", false},
		{"question?", false},
		{"star*", false},
		{"bracket[", false},
		{`back\slash`, false},
		{"a:b", false},
		{"owner:", true},
		{":branch", true},
		{"owner:branch:extra", true},
		{strings.Repeat("a", 256), false},
	}
	for _, tc := range invalid {
		if _, err := validateGitRef("ref", tc.ref, tc.allow); err == nil {
			t.Errorf("invalid ref %q (allowSource=%v) accepted", tc.ref, tc.allow)
		}
	}
}

func TestWorkflowIDCommitAndInputs(t *testing.T) {
	if got, err := normalizeWorkflowID("  ci.yml "); err != nil || got != "ci.yml" {
		t.Fatalf("normalizeWorkflowID = %q, %v", got, err)
	}
	for _, bad := range []string{"", "path/ci.yml", "../ci.yml", "bad id", ".hidden"} {
		if _, err := normalizeWorkflowID(bad); err == nil {
			t.Errorf("invalid workflow id %q accepted", bad)
		}
	}
	if got, err := normalizeCommitID("  abcdef1 "); err != nil || got != "abcdef1" {
		t.Fatalf("normalizeCommitID = %q, %v", got, err)
	}
	if got, err := normalizeCommitID(""); err != nil || got != "" {
		t.Fatalf("empty commit = %q, %v", got, err)
	}
	for _, bad := range []string{"xyz", "abc", "a" + strings.Repeat("b", 64)} {
		if _, err := normalizeCommitID(bad); err == nil {
			t.Errorf("invalid commit %q accepted", bad)
		}
	}
	got, display, err := normalizeWorkflowInputs(map[string]string{"env": "prod"})
	if err != nil || got["env"] != "prod" || !strings.Contains(display, `"prod"`) {
		t.Fatalf("workflow inputs = %v, %q, %v", got, display, err)
	}
	if got, display, err := normalizeWorkflowInputs(nil); err != nil || got != nil || display != "" {
		t.Fatalf("empty inputs = %v, %q, %v", got, display, err)
	}
	invalidInputs := []map[string]string{
		{"bad name": "x"},
		{"": "x"},
		{"key": "a\x00b"},
		{"key": strings.Repeat("a", 2001)},
		{strings.Repeat("k", 64) + "x": "v"},
	}
	for _, inputs := range invalidInputs {
		if _, _, err := normalizeWorkflowInputs(inputs); err == nil {
			t.Errorf("invalid workflow inputs accepted: %v", inputs)
		}
	}
	tooMany := map[string]string{}
	for i := 0; i < 21; i++ {
		tooMany[string(rune('a'+i))] = "v"
	}
	if _, _, err := normalizeWorkflowInputs(tooMany); err == nil {
		t.Fatal("too many workflow inputs accepted")
	}
}

func TestPagingAndState(t *testing.T) {
	if err := validatePaging(1, 30); err != nil {
		t.Fatalf("valid paging rejected: %v", err)
	}
	if err := validatePaging(0, 0); err != nil {
		t.Fatalf("default paging rejected: %v", err)
	}
	if err := validatePaging(-1, 30); err == nil {
		t.Fatal("negative page accepted")
	}
	if err := validatePaging(1, 101); err == nil {
		t.Fatal("oversized limit accepted")
	}
	if err := validatePositiveID("number", 0); err == nil {
		t.Fatal("zero id accepted")
	}
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"", "open"},
		{" OPEN ", "open"},
		{"closed", "closed"},
		{"all", "all"},
	} {
		got, err := normalizeState(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("normalizeState(%q) = %q, %v", tc.in, got, err)
		}
	}
	if _, err := normalizeState("merged"); err == nil {
		t.Fatal("invalid state accepted")
	}
}
