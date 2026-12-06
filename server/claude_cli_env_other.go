//go:build !unix

package server

import (
	"os"
	"strings"
)

// claudeCLIEnv drops server secrets on platforms without the executor allow-list.
func claudeCLIEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		u := strings.ToUpper(kv)
		if strings.HasPrefix(u, "ARTEX_") || strings.HasPrefix(u, "ANTHROPIC_") || strings.HasPrefix(u, "OPENAI_") || strings.Contains(u, "SECRET") || strings.Contains(u, "TOKEN") && !strings.HasPrefix(u, "CLAUDE_") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "DISABLE_AUTOUPDATER=1")
}
