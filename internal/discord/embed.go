package discord

import (
	"fmt"
	"strings"

	"github.com/nananek/ghetc-connector/internal/approval"
)

const (
	embedColorPending  = 0x5865F2
	embedColorApproved = 0x57F287
	embedColorDenied   = 0xED4245
	embedColorQuestion = 0xFEE75C
	embedColorExpired  = 0x99AAB5
	embedColorCanceled = 0x99AAB5

	embedMaxDescription = 4096
	embedMaxFieldName   = 256
	embedMaxFieldValue  = 1024
	embedMaxFields      = 25
	embedMaxTotal       = 6000
	embedMaxTitle       = 256
)

func pendingComponents(id string) []Component {
	return []Component{{
		Type: ComponentActionRow,
		Components: []Component{
			{Type: ComponentButton, Style: ButtonStyleSuccess, Label: "承認", CustomID: customID("approve", id)},
			{Type: ComponentButton, Style: ButtonStyleDanger, Label: "拒否", CustomID: customID("deny", id)},
			{Type: ComponentButton, Style: ButtonStyleSecondary, Label: "質問", CustomID: customID("question", id)},
		},
	}}
}

func buildEmbed(e approval.Entry, res *approval.Resolution) Embed {
	title := "ghetc-connector 承認依頼"
	desc := "内容を確認して「承認」「拒否」「質問」のいずれかを選んでください。"
	color := embedColorPending
	if res != nil {
		title = "承認依頼（" + res.StatusLabel() + "）"
		switch res.Kind {
		case approval.KindApproved:
			color = embedColorApproved
			desc = "承認されました。エージェントが操作を実行します。"
		case approval.KindDenied:
			color = embedColorDenied
			desc = "拒否されました。操作は実行されません。"
		case approval.KindQuestion:
			color = embedColorQuestion
			desc = "エージェントへ質問を返しました。操作は実行されません。"
		case approval.KindTimeout:
			color = embedColorExpired
			desc = "期限切れのため、操作は実行されません。"
		case approval.KindCanceled:
			color = embedColorCanceled
			desc = "取り消されたため、操作は実行されません。"
		}
	}

	embed := Embed{
		Title:       truncateUnits(title, embedMaxTitle),
		Description: truncateUnits(desc, embedMaxDescription),
		Color:       color,
	}
	used := units(embed.Title) + units(embed.Description)

	addField := func(name, value string) bool {
		if len(embed.Fields) >= embedMaxFields {
			return false
		}
		name = truncateUnits(name, embedMaxFieldName)
		value = truncateUnits(value, embedMaxFieldValue)
		cost := units(name) + units(value)
		if used+cost > embedMaxTotal {
			return false
		}
		embed.Fields = append(embed.Fields, EmbedField{Name: name, Value: value})
		used += cost
		return true
	}
	addLong := func(name, value string) {
		if value == "" {
			return
		}
		chunks := splitUnits(value, embedMaxFieldValue)
		for i, chunk := range chunks {
			fieldName := name
			if i > 0 {
				fieldName = name + "（続き）"
			}
			if !addField(fieldName, chunk) {
				return
			}
		}
	}

	providerLabel := e.Request.ProviderLabel
	if providerLabel == "" {
		providerLabel = e.Request.Provider
	}
	addField("操作", fmt.Sprintf("%s (%s)", e.Request.ActionLabel, e.Request.Action))
	addField("対象", providerLabel+" / "+e.Request.Repository)

	if res != nil && res.Kind == approval.KindQuestion {
		addLong("質問", res.Question)
	} else {
		for _, f := range e.Request.Fields {
			addLong(f.Name, f.Value)
		}
	}
	return embed
}

func utf16Len(r rune) int {
	if r < 0x10000 {
		return 1
	}
	return 2
}

func units(s string) int {
	n := 0
	for _, r := range s {
		n += utf16Len(r)
	}
	return n
}

func truncateUnits(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if units(s) <= max {
		return s
	}
	var b strings.Builder
	used := 0
	for _, r := range s {
		n := utf16Len(r)
		if used+n > max-1 {
			break
		}
		b.WriteRune(r)
		used += n
	}
	b.WriteString("…")
	return b.String()
}

func splitUnits(s string, max int) []string {
	if s == "" || max <= 0 {
		return nil
	}
	var out []string
	var b strings.Builder
	used := 0
	for _, r := range s {
		n := utf16Len(r)
		if used+n > max && used > 0 {
			out = append(out, b.String())
			b.Reset()
			used = 0
		}
		b.WriteRune(r)
		used += n
	}
	if b.Len() > 0 {
		out = append(out, b.String())
	}
	return out
}
