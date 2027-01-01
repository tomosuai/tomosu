# Tomosu in your AI assistant (MCP)

`tomosu mcp` puts everything the console and the CLI do into Claude Code, Claude Desktop, Cursor, VS Code or any other MCP client: connect code, connect OpenTelemetry (or read what is already in Datadog), scan, read findings and production signals, act on fixes, write and contribute rules, and run the engine's settings. The engine runs inside the MCP server, so there is nothing else to install or start.

## Install

| How | Command |
|---|---|
| npm (any MCP client) | `claude mcp add tomosu -- npx -y @tomosu/mcp` |
| Homebrew | `brew install tomosuai/tap/tomosu`, then `tomosu mcp install claude-code` |
| Install script | `curl -fsSL https://raw.githubusercontent.com/tomosuai/tomosu/main/scripts/install.sh \| sh`, then `tomosu mcp install claude-code` |
| Docker | `docker run -i --rm ghcr.io/tomosuai/tomosu mcp` |
| Claude Desktop | open the `tomosu.mcpb` file attached to each release |
| Already have `tomosu` | `tomosu mcp install claude-code\|claude-desktop\|cursor\|vscode` |

`tomosu mcp install` writes the assistant's own settings file and keeps everything else in it: `.mcp.json` for Claude Code (`--global` for every project), Claude Desktop's `claude_desktop_config.json`, `.cursor/mcp.json` (`--global`: `~/.cursor/mcp.json`) and `.vscode/mcp.json`. Restart the assistant, then ask it *"What should I fix first?"*.

macOS and Linux (Intel and ARM) are supported. On Windows, use WSL or Docker for now.

The npm package is a small launcher: on first start it downloads the signed release for your computer from GitHub, checks it against the SHA-256 written into the package when the release was built (the same sums as the release's `checksums.txt`), and keeps it in `~/.tomosu/mcp-bin/<version>`. `TOMOSU_BIN=/path/to/tomosu` uses a binary you already have.

## How it works

The MCP server is a third front door on the engine, next to the console and the CLI. Each tool runs the same command code the terminal runs, in the server's process, and those commands call the engine's API. There is one code path for all three, so they answer the same.

```
tomosu mcp                         the engine runs inside it: data in ~/.tomosu/data, console on a loopback port
tomosu mcp --engine URL            use a running engine instead (team engine, or tomosu run on this computer)
tomosu mcp --otlp                  receive OpenTelemetry on localhost 4317/4318 from the start
tomosu mcp --scope read|write|admin   which tools to offer (default: admin inside, read with --engine)
tomosu mcp --http ADDR --engine URL   the same tools over HTTP, for a team (below)
```

The server speaks MCP over standard input and output; everything it logs goes to standard error. It needs no new dependency: the protocol is implemented in `engine/mcp` with the standard library, so the engine still builds offline and air-gapped.

## Connecting code and OpenTelemetry

- **Code on this computer:** `connect_code` indexes a folder (default: the one the assistant is in) into the engine's code indexes. Code never leaves the computer.
- **Code on a host:** `connect_code_host` connects GitHub (your own GitHub App), GitLab or Bitbucket; `sign_in` signs you in so pull requests are yours; `scan` with `repo` scans any branch.
- **OpenTelemetry from apps on this computer:** `otel_setup` with `receive: true` opens the receiver on localhost and prints the exact settings; `otel_verify` shows what arrives.
- **Production behind an OpenTelemetry Collector:** `otel_setup` with `collector: true` prints a second exporter with settings that can never slow the pipeline. Production servers cannot reach a laptop, so point it at a team engine and use `--engine`.
- **Production already in Datadog:** `connect_datadog` reads recent spans and logs with a read-only API key and an application key (scopes `apm_read` and `logs_read_data`), turns them into OpenTelemetry and hands them to the engine, every minute while the server runs. Set `DD_API_KEY` and `DD_APP_KEY` where the server starts to keep the keys out of the conversation. Data goes from Datadog to this computer only. It sees what Datadog has indexed (sampled traces, indexed logs), reads at most 5,000 spans and 5,000 logs a minute, and stops at a refusal or rate limit until the next minute. When there is more, the next minute continues where the last one stopped, and `connect_datadog` with action `status` says how far behind it is; name `services` or `env` to read less. For the link to code, Datadog's `version` tag should be the deployed git commit.

## The tools

39 tools cover every feature in [parity.md](parity.md) and every command in the help. Related actions share a tool with an `action` argument, because assistants choose badly among hundreds of tools.

| Job | Tools |
|---|---|
| Set up and connect | `health`, `connect_code`, `otel_setup`, `otel_verify`, `connect_datadog`, `connect_code_host`, `sign_in`, `ingest`, `index`, `publish` |
| Scan | `scan` (folder, branch, public repository, on the engine), `scans`, `report` (scan and runtime PDFs) |
| Findings and fixes | `findings`, `finding`, `fix` (accept, reject, accept all, reject all, one pull request, revert, CI/CD check), `fix_draft`, `autofix`, `fix_prs`, `fix_timeline` |
| Production | `services`, `service`, `graph` |
| Rules and contributions | `rules_catalog`, `rule_write`, `rule_customize`, `rule_bundles`, `contribute`, `signals` |
| Agent, numbers, admin | `agent`, `memory`, `purge`, `dashboard` (with audit and background tasks), `settings`, `keys`, `unlock_link`, `cloud`, `prorules`, `profile` |

Prompts (slash commands in Claude Code): *Triage this repository*, *Why is this service failing?*, *Instrument this service with OpenTelemetry*, *Review my change before merge*, *Turn this incident into a rule*.

Left out on purpose, each for a reason in `mcpLeftOut` (`engine/cmd/engine/mcp_tools.go`): `run` and `ui` (the server is itself an engine), `rules watch` (never returns), `dev`, `keys generate`, `rules bundle` and `rules verify` (for building the engine and its rule bundles), `memory show` (raw model memory stays in the terminal), and the browser steps of a sign-in (a tool returns the link; you finish in the browser).

## Safety

- **Changes are proposals.** Tools that change code, data or settings are marked destructive. Before acting, the server asks you to confirm through the assistant (MCP elicitation). When the assistant cannot ask, nothing happens: the tool answers with the question, and runs only when called again with `confirmed: true`, which the server's instructions tell the assistant to set only after you said yes. `purge` shows the counts before asking. A value that starts with `-` is refused, so nothing passed to a tool can act as a command flag such as `--yes`.
- **Scopes decide what is listed.** `--scope read` offers only tools that look; `write` adds scans and fixes; `admin` adds settings, keys and purge. A team engine also checks every request's key itself.
- **Privacy.** Findings, code snippets in them and redacted runtime evidence go to the assistant you chose, the same as model assist with your own provider. Nothing goes to Tomosu cloud. See [PRIVACY.md](PRIVACY.md).
- **The telemetry pipeline is never slowed.** The Datadog reader is bounded per minute and never retries in a loop; OpenTelemetry arrives over OTLP as always.

## For a team: MCP over HTTP

```bash
tomosu mcp --http 0.0.0.0:7601 --engine http://engine:7600
```

Each request is one JSON-RPC message POSTed to `/mcp` with `Authorization: Bearer <access key>` (create keys with `keys create --scope read|write`). The engine checks the key before anything runs (a key it does not know gets 401) and decides what that person or script may do; the server never borrows anyone's sign-in. The engine must be at least as new as this server. Over HTTP the server cannot ask you to confirm, so changes always need `confirmed: true`. A request from a web page on another site (an `Origin` header naming another host) is refused with 403. Put it behind TLS.

Over HTTP the server is not on your computer, so only what the engine does for your key is offered. Left out are the tools and arguments that work on files, sign-ins or settings of the computer the MCP server runs on: scanning or connecting a local folder, PDF reports, writing rules, rule bundles, `purge`, `connect_datadog`, `sign_in` and turning Tomosu cloud on or off. `scan` takes public GitHub repositories, and accepting a fix opens a pull request (`pull_request: true`). Use `tomosu mcp --engine URL` on your own computer for the rest. The list is `mcpOverHTTP` in `engine/cmd/engine/mcp_http.go`; a new tool is not offered over HTTP until it is added there.

Sign-in for claude.ai connectors (OAuth) is not available yet.

## Releases

Each release builds the install packages from `packaging/mcp` with `scripts/mcp-packages.sh`, using the names in `branding.yaml`: the npm package, the Homebrew formula, the Claude Desktop extension (`.mcpb`) and the MCP Registry entry (`server.json`). The last three are attached to the GitHub release. npm is published with trusted publishing (no token) once the repository variable `NPM_TRUSTED_PUBLISHING` is `true`, and the Homebrew tap (`<org>/homebrew-tap`) once the `HOMEBREW_TAP_TOKEN` secret is set in the `release` environment; until then the release still succeeds. npm's trusted publisher can only be added to a package that exists, so the first version is published by hand, from a terminal (npm asks for two-factor authentication only when it can prompt, so run it in Terminal rather than through a tool): `npm publish --access public --tag next` from the `npm/` folder `scripts/mcp-packages.sh` builds, then add the trusted publisher (this repository, workflow `release.yml`, environment `release`) and set the variable. The MCP Registry entry is published by `.github/workflows/mcp-registry.yml` when a release (not a pre-release) is published, with GitHub OIDC and no secret; to publish a release again, run that workflow by hand with its tag.

## Troubleshooting

- **The assistant lists no Tomosu tools:** run `tomosu mcp` in a terminal; it prints `MCP server ready` on standard error, or why it could not start. Restart the assistant after `mcp install`.
- **A tool says the engine is on another computer:** `connect_code` writes indexes into the engine's folder, so it only works for an engine on this computer. For a team engine, deliver indexes from CI (`index` tool, push) or connect the repository.
- **`connect_datadog` says the keys were refused:** the application key needs `apm_read` and `logs_read_data`; check the site (`datadoghq.eu`, `us3.datadoghq.com`, ...).
