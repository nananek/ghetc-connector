package discord

import (
	"fmt"
	"strings"
	"testing"

	"github.com/nananek/ghetc-connector/internal/approval"
)

func checkEmbedLimits(t *testing.T, e Embed) {
	t.Helper()
	if units(e.Title) > embedMaxTitle {
		t.Errorf("title units = %d", units(e.Title))
	}
	if units(e.Description) > embedMaxDescription {
		t.Errorf("description units = %d", units(e.Description))
	}
	if len(e.Fields) > embedMaxFields {
		t.Errorf("fields = %d, max %d", len(e.Fields), embedMaxFields)
	}
	total := units(e.Title) + units(e.Description)
	for _, f := range e.Fields {
		if units(f.Name) > embedMaxFieldName {
			t.Errorf("field name units = %d: %q", units(f.Name), f.Name)
		}
		if units(f.Value) > embedMaxFieldValue {
			t.Errorf("field value units = %d: %q", units(f.Value), f.Name)
		}
		total += units(f.Name) + units(f.Value)
	}
	if total > embedMaxTotal {
		t.Errorf("embed total units = %d, max %d", total, embedMaxTotal)
	}
}

func TestBuildEmbedFitsDiscordLimitsForMaxRequest(t *testing.T) {
	fields := make([]approval.Field, 0, approval.MaxFields)
	var expected strings.Builder
	remaining := approval.MaxFieldsTotalUnits
	for i := 0; i < approval.MaxFields; i++ {
		name := fmt.Sprintf("項目%02d-%s", i, strings.Repeat("名", 10))
		length := 2
		if i < 4 {
			length = 1110
		}
		if i == approval.MaxFields-1 {
			length = remaining
			if length > 2000 {
				length = 2000
			}
		}
		if length < 1 {
			length = 1
		}
		value := fmt.Sprintf("%02d", i) + strings.Repeat("あ", length-2)
		if i == approval.MaxFields-1 {
			value = strings.Repeat("い", length)
		}
		remaining -= units(value)
		fields = append(fields, approval.Field{Name: name, Value: value})
		if i < approval.MaxFields-1 {
			expected.WriteString(value)
		}
	}
	// The final value is whatever remains up to the limit.
	if remaining > 0 {
		fields[len(fields)-1].Value += strings.Repeat("x", remaining)
	}
	req := approval.Request{
		Action: "issue.update", ActionLabel: "Issue / PR を更新", Provider: "github", Repository: "owner/repository",
		Fields: fields,
	}
	if err := approval.ValidateRequest(req); err != nil {
		t.Fatalf("max test request should be valid: %v", err)
	}
	embed := buildEmbed(approval.Entry{Request: req}, nil)
	checkEmbedLimits(t, embed)

	// Every dynamic field's content must be present in order, split only by
	// continuation fields with the same name prefix.
	var got strings.Builder
	seen := 0
	for _, f := range embed.Fields[2:] {
		if !strings.HasPrefix(f.Name, "項目") {
			t.Fatalf("unexpected field %q", f.Name)
		}
		got.WriteString(f.Value)
		seen++
	}
	var want strings.Builder
	for _, f := range fields {
		want.WriteString(f.Value)
	}
	if got.String() != want.String() {
		t.Fatalf("embed dropped or reordered content: got %d units, want %d units, fields=%d", units(got.String()), units(want.String()), seen)
	}
}

func TestBuildEmbedQuestionAndStatuses(t *testing.T) {
	req := approval.Request{
		Action: "comment.create", ActionLabel: "コメントを投稿", Provider: "gitea", Repository: "o/r",
		Fields: []approval.Field{{Name: "対象", Value: "#1"}, {Name: "本文", Value: strings.Repeat("本文", 500)}},
	}
	question := strings.Repeat("😀", 2000) // 4000 UTF-16 units
	embed := buildEmbed(approval.Entry{Request: req}, &approval.Resolution{Kind: approval.KindQuestion, Question: question})
	checkEmbedLimits(t, embed)
	if embed.Color != embedColorQuestion || !strings.HasPrefix(embed.Title, "承認依頼（質問済み") {
		t.Fatalf("question embed = %+v", embed)
	}
	var q strings.Builder
	for _, f := range embed.Fields {
		if strings.HasPrefix(f.Name, "質問") {
			q.WriteString(f.Value)
		}
		if f.Name == "本文" {
			t.Fatal("question card must not keep the old long body")
		}
	}
	if q.String() != question {
		t.Fatalf("question was altered: got %d units, want %d", units(q.String()), units(question))
	}

	for _, tc := range []struct {
		kind  approval.Kind
		color int
		title string
	}{
		{approval.KindApproved, embedColorApproved, "承認依頼（承認済み）"},
		{approval.KindDenied, embedColorDenied, "承認依頼（拒否済み）"},
		{approval.KindTimeout, embedColorExpired, "承認依頼（期限切れ）"},
		{approval.KindCanceled, embedColorCanceled, "承認依頼（取り消し）"},
	} {
		e := buildEmbed(approval.Entry{Request: req}, &approval.Resolution{Kind: tc.kind})
		checkEmbedLimits(t, e)
		if e.Color != tc.color || e.Title != tc.title {
			t.Errorf("kind %s: title=%q color=%x", tc.kind, e.Title, e.Color)
		}
	}
}
