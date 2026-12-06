package claudecli

import (
	"fmt"
	"strings"

	"github.com/Autumn-27/norma/llm"
)

// RenderPrompt flattens a transcript into the single stdin prompt `claude -p`
// takes. One user message (the common tool-less case: compaction input, judge
// input, summary chunks) is passed through verbatim so the model sees exactly
// what the API engines would send. Longer transcripts are rendered as a tagged
// conversation, with earlier tool calls/results turned into plain text (each
// CLI process is stateless; ARTEX owns the tool loop).
func RenderPrompt(msgs []llm.Message, withTools bool) string {
	if len(msgs) == 1 && msgs[0].Role == llm.RoleUser {
		return blocksText(msgs[0].Content)
	}
	var b strings.Builder
	if withTools {
		b.WriteString("Below is the transcript so far; earlier tool calls and their results appear as bracketed text. " +
			"Continue the task: when you need a tool, call it through the tool interface (never write a tool call as text); " +
			"otherwise reply with the next assistant message.\n\n")
	} else {
		b.WriteString("Below is a conversation transcript. Reply only with the next assistant message.\n\n")
	}
	for _, m := range msgs {
		role := "user"
		if m.Role == llm.RoleAssistant {
			role = "assistant"
		}
		fmt.Fprintf(&b, "<%s>\n%s\n</%s>\n\n", role, blocksText(m.Content), role)
	}
	return b.String()
}

func blocksText(blocks []llm.ContentBlock) string {
	var parts []string
	for _, c := range blocks {
		switch c.Type {
		case llm.BlockText:
			if c.Text != "" {
				parts = append(parts, c.Text)
			}
		case llm.BlockToolUse:
			parts = append(parts, fmt.Sprintf("[tool call %s: %s]", c.Name, strings.TrimSpace(string(c.Input))))
		case llm.BlockToolResult:
			res := blocksText(c.Content)
			if c.IsError {
				res = "ERROR: " + res
			}
			parts = append(parts, "[tool result: "+res+"]")
			// thinking / redacted thinking blocks are dropped: they are not
			// portable across providers and not needed as context.
		}
	}
	return strings.Join(parts, "\n")
}
