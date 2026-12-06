# Claude Code CLI engine for LLM profiles (plan, not yet implemented)

Status: **on hold, pending a sandbox-architecture decision.** No code for this
exists in this repo yet.

## Goal

Let an LLM profile use the locally installed `claude` CLI, authenticated via
the operator's own Claude subscription (OAuth login), as a backend instead of
an Anthropic API key. Reference implementation: `khm1102/artex-ko` commit
`0678a9d` ("Claude Code CLI 엔진 지원 추가").

## How the reference implementation works

Adds `engine: api | claude_code` to LLM profiles. For `claude_code`, instead
of an API call, it shells out to the real `claude` binary non-interactively:

```
claude --print --output-format stream-json --verbose --setting-sources '' --strict-mcp-config ...
```

(`--print` is the long form of `-p` — one-shot headless mode, not an
interactive session. Multi-turn work re-invokes with `--resume`.)

Pieces (new, mostly self-contained packages):
- `agent/claudecli` (session/event/budget): spawns the CLI via
  `exec.CommandContext`, parses its NDJSON (`stream-json`) output, and wraps
  the run in a host-driven turn/wall-clock budget (the CLI has no native
  `--max-turns`), killing and `--resume`-ing with a wrap-up instruction when
  the budget is hit.
- `agent/mcpserve`: a throwaway loopback MCP server exposing ARTEX's own
  extra tools so the `claude` subprocess can call back into them.
- `agent/guardbridge` + `cmd/artex guard-hook`: routes the CLI's own
  PreToolUse/PostToolUse hooks through ARTEX's existing `guard.Guard`
  approval/interception system. Fails closed (deny) on any transport error.
- `agent/capture_claude.go`: glue — wires the three together per role
  (Worker/Planner/MainAgent/Chat) and maps every `claudecli.Event` onto
  `db.Activity` so the UI/audit trail matches the normal execution path.

This is a legitimate use of Claude Code: `-p`/`--print` is Anthropic's own
documented headless/scripting interface, and the CLI's own OAuth session
talks to Anthropic as itself. (A different approach — calling the Anthropic
API directly with a token pulled from Claude Code's credential store while
spoofing the Claude Code user-agent/system-prompt/tool names to dodge
Anthropic's own OAuth-billing third-party-app classifier — was raised and
explicitly rejected for this repo: that one evades Anthropic's own anti-abuse
controls rather than using a supported interface, and should not be built
here under any framing.)

## The blocking problem: sandbox bypass

This repo (unlike artex-ko) separates agent execution into its own
`artex-runner` container (`agent/sandbox.go`: `SandboxRunner` /
`CurrentSandboxExecutor()` / `SandboxRequired()`). The main `artex` server
container has no `USER` directive in the Dockerfile — it runs as **root** —
and only drops privilege to the unprivileged `artex-exec` (uid 10001) user
for each Bash/shell/custom-tool subprocess it spawns itself
(`cmd/artex/main.go` `-exec-uid` → `server.ResolveExecPrivilege`). That
targeted drop is what the startup "agent isolation self-test" checks.

`claudecli.Session.RunTurn`'s plain `exec.CommandContext` does not go
through that path. Ported as-is:
- The `claude` subprocess (and its own *built-in* Bash/Read/Write/Edit tools,
  which run inside the CLI's own process — only authorization is gated by
  `guardbridge`, not OS-level privilege) would run as **root**, inside the
  **server's own container** — not the disposable, credential-free
  `artex-runner` container other task execution is confined to.
- Even with an added uid-10001 drop on the `claude` subprocess itself, it's
  still the same container: same filesystem as `/app/keys` and `/app/data`,
  same network reach to Postgres. The whole point of `artex-runner` is that
  a single task's blast radius is one disposable container with no secrets
  and no DB credentials — that guarantee goes away for this engine.

Default Docker Compose deployment (`docker-compose.yml`) sets
`ARTEX_SANDBOX=required`, so `SandboxRequired()` is `true` in the standard
setup this repo ships (confirmed via the running stack: startup log shows
`ARTEX_SANDBOX=required: connected to artex-runner`).

## Options on the table (none chosen yet)

1. **Disable `claude_code` engine whenever `SandboxRequired()` is true**
   (recommended). Reject saving/activating such a profile at the server
   layer while sandboxing is required. Smallest implementation, closest to
   a straight port. Real-world effect: the engine is unusable in this
   repo's default Docker deployment; it only works if the operator sets
   `ARTEX_SANDBOX=off`, which also degrades *all* other task execution to
   unsandboxed in the server container, not just this engine.
2. **Move the `claude` subprocess execution into the `artex-runner`
   container.** Keeps the isolation guarantee even with sandboxing
   required. Needs: `claude` CLI installed in the runner/worker image;
   `mcpserve`/`guardbridge` loopback servers reachable from the runner
   side (network/auth redesign, since they're `127.0.0.1`-only today); a
   place to persist the CLI's OAuth credentials across the runner's
   per-task disposable containers; and a new execution-dispatch shape in
   `agent/worker.go` (today's `SandboxRunner.Exec()` is request/response,
   not "run a subprocess and stream NDJSON back"). Substantially larger,
   not scoped for a single session.
3. **Ignore it, run in the server process as artex-ko does**, just with a
   UI warning. Fastest, reuses the most code, but accepts the isolation
   bypass above for real pentest workloads. Not recommended.

## Next step

Pick one of the above (or a variant) before writing any code. Nothing in
`agent/`, `server/`, `db/`, or the web LLM settings page should be touched
for this feature until that's decided.
