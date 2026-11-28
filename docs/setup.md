# One-step setup: `setup.sh`

`./setup.sh` at the top of the repository sets Tomosu up for you. It asks what you want, then only
what that needs, and checks each step.

```bash
git clone https://github.com/tomosuai/tomosu && cd tomosu
./setup.sh
```

| Mode | What it does | Needs |
|---|---|---|
| `./setup.sh demo` | Starts the demo (an instrumented shop, its traffic, a Collector and the engine), waits for the console and opens it | Docker; ports 7600, 8000, 4317, 4318 |
| `./setup.sh scan` | Gets the CLI, then scans a folder, or a GitHub repository (a public one straight from GitHub; a private one cloned with your own git access); `--pdf` adds a report | Go 1.24+, a C compiler and GNU Make 4.3+, or Docker |
| `./setup.sh engine` | Indexes your code, starts the engine, opens the console, writes your telemetry settings and shows what is left (`tomosu health`) | the same |
| `./setup.sh status` | What is running, and what is left to set up | |
| `./setup.sh stop` | Stops the engine it started (`--all` also stops the demo); deletes nothing | |

**The CLI.** With Go 1.24+, a C compiler and GNU Make 4.3+ it builds `bin/tomosu` (`make deps
snapshot`; on macOS install `gmake` with `brew install make`). Without them it builds a Docker image
from this checkout and runs the same commands in a container. A binary or image built from an older
commit is rebuilt, never used silently. `--build native|docker` chooses.

## What `engine` asks

| Question | Option | Default |
|---|---|---|
| Your code: a folder or a GitHub URL | `--repo` | the folder you ran it from |
| The service name your app reports (`OTEL_SERVICE_NAME`) | `--service` | the folder's name |
| Environment (`deployment.environment.name`) | `--env` | `dev` |
| Will other machines or containers send telemetry? | `--network` | no: everything listens on this computer only |
| Do you already run an OpenTelemetry Collector? | `--collector yes\|no` | no |
| A model for Tomosu Agent (optional) | `--model`, `--model-name`, `--model-key-env` | none |
| Open Connect GitHub when the engine is up? | `--github yes\|no` | no |

With `--network`, the OTLP ports listen on the network and the engine requires a token
(`--ingest-token-file`); the console stays on this computer. If the demo holds 7600, 4317 and 4318,
it offers 7610, 14317 and 14318 (or pass `--ui-port`, `--grpc-port`, `--http-port`).

It then writes, ready to paste:

- `~/.tomosu/setup/collector-exporter.yaml`: the exporter to add to your Collector, next to your
  current backend, with the safe settings (small queue, short retries; with `--network`, the token).
- `~/.tomosu/setup/app.env`: the variables for your app's OpenTelemetry SDK when there is no
  Collector, with `service.version` set to the commit it indexed.

Your app's code still needs OpenTelemetry (traces, metrics and logs with the attributes Tomosu reads).
That is a code change the script does not make; the
[Work with Claude](https://tomosu.ai/docs/get-started/work-with-claude) prompts do it for you.

## Without questions

Every question has an option, and `--yes` takes the default for the rest, so CI, scripts and Claude
can run it:

```bash
./setup.sh demo --yes
./setup.sh scan --repo ~/src/shop --pdf shop.pdf
./setup.sh scan --repo https://github.com/psf/requests --public
./setup.sh engine --repo ~/src/shop --service shop --collector yes --yes
ANTHROPIC_API_KEY=… ./setup.sh engine --repo ~/src/shop --model anthropic --yes
```

A model key is read from its usual variable (`ANTHROPIC_API_KEY`, `OPENAI_API_KEY`,
`GEMINI_API_KEY`), from `--model-key-env VAR`, or typed with the input hidden; never from the command
line, so it stays out of your shell history.

## What it never does

- Install anything without your yes (`--yes` counts as yes), or use `sudo` on its own.
- Delete data: `stop` stops processes only; the demo keeps its data, the engine keeps
  `~/.tomosu/data` (or the `tomosu-data` Docker volume).
- Change your code, or accept or apply a fix.

## Files

| Path | Holds |
|---|---|
| `~/.tomosu/setup/.env` | The model settings the engine reads (readable only by you) |
| `~/.tomosu/setup/engine.log`, `build.log`, `index.log`, `demo.log` | Logs, for when something fails |
| `~/.tomosu/setup/last-scan.txt` | The last scan's output |
| `~/.tomosu/setup/ingest-token` | The token collectors send, with `--network` |
| `~/.tomosu/data` | The engine's data folder (native); the `tomosu-data` volume with Docker |
| `~/.tomosu/src/<name>` | Repositories it cloned for you |

It runs on macOS (Bash 3.2 and newer) and Linux. On Windows, use WSL.
