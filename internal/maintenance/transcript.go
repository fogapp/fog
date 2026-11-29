package maintenance

import (
	"encoding/json"
	"strings"

	"gitea.lan/matthew/fog/internal/store"
)

// Entry is one readable piece of a case's conversation: what someone said,
// a tool the mechanic called, or what came back.
type Entry struct {
	Role    string `json:"role" ts:"\"operator\" | \"mechanic\" | \"tool\""`
	Author  string `json:"author,omitempty"`
	Text    string `json:"text,omitempty"`
	Tool    string `json:"tool,omitempty"`
	Input   string `json:"input,omitempty"`
	IsError bool   `json:"isError,omitempty"`
	At      string `json:"at"`
}

// maxEntryText bounds one entry as the page shows it; the case keeps all
// of it.
const maxEntryText = 8 << 10

// Transcript renders a case's stored turns for the page. Thinking is left
// out (the API returns none of it to read), and tool results are clipped.
func Transcript(msgs []store.CaseMessage) []Entry {
	out := []Entry{}
	tools := map[string]string{}
	for _, m := range msgs {
		var body struct {
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal([]byte(m.Content), &body) != nil {
			continue
		}
		var blocks []struct {
			Type      string          `json:"type"`
			Text      string          `json:"text"`
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Input     json.RawMessage `json:"input"`
			ToolUseID string          `json:"tool_use_id"`
			IsError   bool            `json:"is_error"`
			Content   json.RawMessage `json:"content"`
		}
		if json.Unmarshal(body.Content, &blocks) != nil {
			var s string
			if json.Unmarshal(body.Content, &s) == nil {
				out = append(out, Entry{Role: roleOf(m), Author: m.Author, Text: s, At: m.CreatedAt})
			}
			continue
		}
		for _, b := range blocks {
			switch b.Type {
			case "text":
				if m.Role == "user" && strings.HasPrefix(b.Text, framingPrefix) {
					continue
				}
				if m.Role == "user" && strings.HasPrefix(b.Text, legacyFramingPrefix) {
					b.Text = withoutFraming(b.Text)
				}
				if strings.TrimSpace(b.Text) != "" {
					out = append(out, Entry{Role: roleOf(m), Author: m.Author, Text: b.Text, At: m.CreatedAt})
				}
			case "tool_use":
				tools[b.ID] = b.Name
				out = append(out, Entry{Role: "mechanic", Tool: b.Name, Input: clipText(string(b.Input)), At: m.CreatedAt})
			case "tool_result":
				out = append(out, Entry{Role: "tool", Tool: tools[b.ToolUseID], Text: clipText(resultText(b.Content)), IsError: b.IsError, At: m.CreatedAt})
			}
		}
	}
	return out
}

// withoutFraming is what the page shows of the first message of a case
// opened before the framing had a block of its own: the brief that
// followed the framing in the same block.
func withoutFraming(text string) string {
	const says = "\nThe operator says:\n"
	if i := strings.Index(text, says); i >= 0 {
		return strings.TrimSpace(text[i+len(says):])
	}
	var keep []string
	for _, para := range strings.Split(text, "\n\n") {
		if strings.HasPrefix(para, legacyFramingPrefix) {
			// The kind and app lines, then any facts on the lines after.
			lines := strings.Split(para, "\n")
			for len(lines) > 0 && (strings.HasPrefix(lines[0], legacyFramingPrefix) || strings.HasPrefix(lines[0], "App: ")) {
				lines = lines[1:]
			}
			para = strings.Join(lines, "\n")
		}
		if strings.Contains(para, "declares an extension seam") || strings.Contains(para, "declares no extension seam") || strings.HasPrefix(para, "This case is about fog itself") {
			continue
		}
		if strings.TrimSpace(para) != "" {
			keep = append(keep, para)
		}
	}
	return strings.TrimSpace(strings.Join(keep, "\n\n"))
}

func roleOf(m store.CaseMessage) string {
	if m.Role == "assistant" {
		return "mechanic"
	}
	return "operator"
}

func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Text string `json:"text"`
	}
	json.Unmarshal(raw, &parts)
	var sb strings.Builder
	for _, p := range parts {
		sb.WriteString(p.Text)
	}
	return sb.String()
}

func clipText(s string) string {
	if len(s) > maxEntryText {
		return s[:maxEntryText] + "\n… (cut)"
	}
	return s
}
