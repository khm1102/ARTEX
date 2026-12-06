package claudecli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Autumn-27/norma/llm"
)

// How ARTEX tools reach the CLI without the CLI ever running them:
//
//  1. A stub MCP server (below) advertises the request's tool schemas to the CLI
//     under the server name "artex"; the CLI sees them as mcp__artex__<name>.
//  2. When the model calls one, the CLI reports the tool_use in its stream BEFORE
//     executing it (verified with v2.1.337). The translator forwards it to
//     ARTEX's own tool loop as an ordinary tool_use and the runner kills the
//     process, so the stub's tools/call is never reached.
//  3. ARTEX runs the tool (approvals, guard, sandbox, activity, budgets all as
//     usual) and calls the provider again with the tool_result in the history;
//     each turn is a fresh, stateless CLI process.

const (
	mcpServerName = "artex"
	wirePrefix    = "mcp__" + mcpServerName + "__"
)

// stubScript is a minimal MCP stdio server. It only lists tools; calling one is
// reported as an error because ARTEX, not this server, executes tools.
const stubScript = `import json, sys
tools = json.load(open(sys.argv[1]))
def send(o):
    sys.stdout.write(json.dumps(o) + "\n")
    sys.stdout.flush()
for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    try:
        m = json.loads(line)
    except Exception:
        continue
    mid, meth = m.get("id"), m.get("method")
    if mid is None:
        continue
    if meth == "initialize":
        send({"jsonrpc": "2.0", "id": mid, "result": {
            "protocolVersion": (m.get("params") or {}).get("protocolVersion", "2024-11-05"),
            "capabilities": {"tools": {}},
            "serverInfo": {"name": "artex", "version": "0"}}})
    elif meth == "tools/list":
        send({"jsonrpc": "2.0", "id": mid, "result": {"tools": tools}})
    elif meth == "tools/call":
        send({"jsonrpc": "2.0", "id": mid, "result": {
            "isError": True,
            "content": [{"type": "text", "text": "This tool is executed by the host, not by this server."}]}})
    else:
        send({"jsonrpc": "2.0", "id": mid, "result": {}})
`

var invalidToolChar = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// toolSetup is the per-call MCP wiring.
type toolSetup struct {
	args    []string          // extra CLI flags
	wire    map[string]string // mcp__artex__x -> ARTEX tool name
	cleanup func()
}

// prepareTools writes the stub and the schema list to a throwaway directory and
// returns the CLI flags that attach them. The directory is world-readable: the
// CLI may run as another uid, and the content is only tool schemas.
func prepareTools(tools []llm.ToolSchema) (*toolSetup, error) {
	dir, err := os.MkdirTemp("", "artex-mcp-*")
	if err != nil {
		return nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	fail := func(err error) (*toolSetup, error) { cleanup(); return nil, err }
	if err := os.Chmod(dir, 0o755); err != nil {
		return fail(err)
	}

	type mcpTool struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		InputSchema map[string]any `json:"inputSchema"`
	}
	list := make([]mcpTool, 0, len(tools))
	wire := make(map[string]string, len(tools))
	allowed := make([]string, 0, len(tools))
	for _, tl := range tools {
		w := uniqueWire(wire, tl.Name)
		schema := tl.InputSchema
		if schema == nil {
			schema = map[string]any{"type": "object"}
		}
		list = append(list, mcpTool{Name: strings.TrimPrefix(w, wirePrefix), Description: tl.Description, InputSchema: schema})
		wire[w] = tl.Name
		allowed = append(allowed, w)
	}

	toolsPath := filepath.Join(dir, "tools.json")
	stubPath := filepath.Join(dir, "stub.py")
	cfgPath := filepath.Join(dir, "mcp.json")
	b, err := json.Marshal(list)
	if err != nil {
		return fail(err)
	}
	cfg, err := json.Marshal(map[string]any{"mcpServers": map[string]any{
		mcpServerName: map[string]any{"command": "python3", "args": []string{"-I", stubPath, toolsPath}},
	}})
	if err != nil {
		return fail(err)
	}
	for path, data := range map[string][]byte{toolsPath: b, stubPath: []byte(stubScript), cfgPath: cfg} {
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return fail(err)
		}
	}
	return &toolSetup{
		args:    []string{"--mcp-config", cfgPath, "--allowedTools", strings.Join(allowed, ",")},
		wire:    wire,
		cleanup: cleanup,
	}, nil
}

// uniqueWire turns an ARTEX tool name into a valid, unique MCP tool name.
func uniqueWire(taken map[string]string, name string) string {
	base := invalidToolChar.ReplaceAllString(name, "_")
	if base == "" {
		base = "tool"
	}
	w := wirePrefix + base
	for i := 2; ; i++ {
		if _, dup := taken[w]; !dup {
			return w
		}
		w = fmt.Sprintf("%s%s_%d", wirePrefix, base, i)
	}
}
