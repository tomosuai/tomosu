#!/usr/bin/env bash
# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: Apache-2.0

# One-step setup for the engine: try the demo, scan your code, or run the engine for your services.
#
#   ./setup.sh                 asks what you want, then asks only what that needs
#   ./setup.sh demo            the demo stack: an instrumented shop, its traffic, a Collector and the engine
#   ./setup.sh scan            build the CLI (or a Docker image) and scan a folder or a GitHub repository
#   ./setup.sh engine          run the engine on your code, open the console, and prepare your telemetry settings
#   ./setup.sh status          what is running and what is left to set up
#   ./setup.sh stop            stop what this script started (the demo's data is kept)
#   ./setup.sh --help          every option, for running it without questions (CI, scripts, Claude)
#
# It asks before installing anything, never uses sudo on its own, never deletes data, and keeps what it
# makes in ~/.<product>/setup. Works with macOS's Bash 3.2 and Linux. See docs/setup.md.

set -euo pipefail

CALLER="$PWD"   # relative paths in answers and options are read from where you ran the script
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$ROOT"

# ---- names come from branding.yaml, so a rename keeps working ----
brand() { sed -n "s/^$1:[[:space:]]*\([^#]*\).*/\1/p" "$ROOT/branding.yaml" 2>/dev/null | sed 's/[[:space:]]*$//' | head -1; }
BIN_NAME="$(brand binary_name)"; BIN_NAME="${BIN_NAME:-tomosu}"
DISPLAY="$(brand display_name)"; DISPLAY="${DISPLAY:-Tomosu}"
ORG="$(brand org)"; ORG="${ORG:-tomosuai}"
HOME_DIR="${HOME}/.${BIN_NAME}"
WORK="${HOME_DIR}/setup"            # this script's files: .env, logs, generated settings
DATA="${HOME_DIR}/data"             # the engine's data folder (its default)
IMAGE="${BIN_NAME}-engine:local"    # the Docker image built from this checkout
CONTAINER="${BIN_NAME}-engine"
VOLUME="${BIN_NAME}-data"
COMPOSE=(docker compose -f "$ROOT/demo/docker-compose.yml")

# ---- options (each one also answers a question, so the script can run without asking) ----
MODE=""; REPO_IN=""; PUBLIC=""; SERVICE=""; ENVIRONMENT=""; NETWORK=""; COLLECTOR=""; PDF=""
MODEL=""; MODEL_NAME=""; MODEL_KEY_ENV=""; GITHUB=""; BUILD=""; UI_PORT=""; GRPC_PORT=""; HTTP_PORT=""
ASSUME_YES=0; NO_OPEN=0; STOP_ALL=0

usage() {
  cat <<EOF
$DISPLAY setup

Usage: ./setup.sh [demo|scan|engine|status|stop] [options]

  --repo PATH|URL        the code: a local folder or a GitHub URL (https://github.com/owner/name)
  --public               the GitHub repository is public (scanned straight from GitHub)
  --pdf FILE             scan: also write a PDF report
  --service NAME         engine: the service name your app reports (OTEL_SERVICE_NAME)
  --env NAME             engine: deployment environment (default dev)
  --network              engine: accept telemetry from other machines or containers (adds a token)
  --collector yes|no     engine: you already run an OpenTelemetry Collector
  --model PROVIDER       engine: anthropic, openai, gemini or ollama (default: none)
  --model-name NAME      engine: the model to use (default: a current one for the provider)
  --model-key-env VAR    read the model key from this environment variable (never from the command line)
  --github yes|no        engine: open the console's Connect GitHub page when the engine is up
  --build native|docker  how to get the CLI (default: native if Go, a C compiler and GNU Make are ready)
  --ui-port N --grpc-port N --http-port N   engine ports (defaults 7600, 4317, 4318)
  --yes                  accept the default for every question (installs still need your yes, or --yes)
  --no-open              do not open the browser
  --all                  stop: also stop the demo (otherwise it asks, and says no when nobody answers)
  -h, --help             this help

Examples:
  ./setup.sh demo --yes
  ./setup.sh scan --repo ~/src/shop --pdf shop.pdf
  ./setup.sh scan --repo https://github.com/psf/requests --public
  ./setup.sh engine --repo ~/src/shop --service shop --collector no --yes
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    demo|scan|engine|status|stop) MODE="$1" ;;
    --repo) REPO_IN="${2:-}"; shift ;;
    --public) PUBLIC=yes ;;
    --pdf) PDF="${2:-}"; shift ;;
    --service) SERVICE="${2:-}"; shift ;;
    --env) ENVIRONMENT="${2:-}"; shift ;;
    --network) NETWORK=yes ;;
    --collector) COLLECTOR="${2:-}"; shift ;;
    --model) MODEL="${2:-}"; shift ;;
    --model-name) MODEL_NAME="${2:-}"; shift ;;
    --model-key-env) MODEL_KEY_ENV="${2:-}"; shift ;;
    --github) GITHUB="${2:-}"; shift ;;
    --build) BUILD="${2:-}"; shift ;;
    --ui-port) UI_PORT="${2:-}"; shift ;;
    --grpc-port) GRPC_PORT="${2:-}"; shift ;;
    --http-port) HTTP_PORT="${2:-}"; shift ;;
    --yes|-y) ASSUME_YES=1 ;;
    --no-open) NO_OPEN=1 ;;
    --all) STOP_ALL=1 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "Unknown option: $1 (see ./setup.sh --help)" >&2; exit 2 ;;
  esac
  shift
done

# ---- output ----
if [ -t 1 ]; then B=$'\033[1m'; G=$'\033[32m'; Y=$'\033[33m'; R=$'\033[31m'; D=$'\033[2m'; N=$'\033[0m'; else B=; G=; Y=; R=; D=; N=; fi
step() { printf '\n%s==> %s%s\n' "$B" "$*" "$N"; }
ok()   { printf '%s  ✓%s %s\n' "$G" "$N" "$*"; }
warn() { printf '%s  !%s %s\n' "$Y" "$N" "$*"; }
info() { printf '    %s\n' "$*"; }
die()  { printf '%s  ✗ %s%s\n' "$R" "$*" "$N" >&2; exit 1; }

INTERACTIVE=1; [ -t 0 ] || INTERACTIVE=0
# ask VAR "Question" default
ask() {
  local var="$1" q="$2" def="${3:-}" ans=""
  if [ -n "${!var:-}" ]; then return; fi
  if [ "$ASSUME_YES" = 1 ] || [ "$INTERACTIVE" = 0 ]; then printf -v "$var" '%s' "$def"; return; fi
  if [ -n "$def" ]; then read -r -p "  $q [$def]: " ans; else read -r -p "  $q: " ans; fi
  printf -v "$var" '%s' "${ans:-$def}"
}
# yesno "Question" default(y|n) -> 0 for yes
yesno() {
  local q="$1" def="${2:-n}" ans=""
  if [ "$ASSUME_YES" = 1 ] || [ "$INTERACTIVE" = 0 ]; then [ "$def" = y ]; return; fi
  if [ "$def" = y ]; then read -r -p "  $q [Y/n]: " ans; ans="${ans:-y}"; else read -r -p "  $q [y/N]: " ans; ans="${ans:-n}"; fi
  case "$ans" in [Yy]*) return 0 ;; *) return 1 ;; esac
}
# installs need an explicit yes: --yes counts, a bare Enter does not
confirm_install() {
  local q="$1" ans=""
  if [ "$ASSUME_YES" = 1 ]; then return 0; fi
  if [ "$INTERACTIVE" = 0 ]; then return 1; fi
  read -r -p "  $q [y/N]: " ans
  case "$ans" in [Yy]*) return 0 ;; *) return 1 ;; esac
}

OS="$(uname -s)"
open_url() {
  [ "$NO_OPEN" = 1 ] && return 0
  if [ "$OS" = Darwin ]; then open "$1" >/dev/null 2>&1 || true
  elif command -v xdg-open >/dev/null 2>&1; then xdg-open "$1" >/dev/null 2>&1 || true
  fi
}
have() { command -v "$1" >/dev/null 2>&1; }
port_busy() {
  if have lsof; then lsof -nP -iTCP:"$1" -sTCP:LISTEN >/dev/null 2>&1
  else (exec 3<>"/dev/tcp/127.0.0.1/$1") >/dev/null 2>&1
  fi
}
# wait_http URL seconds
wait_http() {
  local url="$1" left="$2"
  while [ "$left" -gt 0 ]; do
    if curl -fsS -o /dev/null "$url" 2>/dev/null; then return 0; fi
    sleep 3; left=$((left - 3))
  done
  return 1
}

# ---- prerequisites ----
brew_or_apt() { # suggest (and with consent run) an install command for a missing tool
  local what="$1" brewpkg="$2" aptpkg="$3"
  if [ "$OS" = Darwin ] && have brew; then
    if confirm_install "Install $what with 'brew install $brewpkg'?"; then brew install "$brewpkg"; return 0; fi
    info "Install it with: brew install $brewpkg"
  elif have apt-get; then
    info "Install it with: sudo apt-get install -y $aptpkg"
  else
    info "Install $what, then run this script again."
  fi
  return 1
}

need_docker() {
  have docker || { warn "Docker is not installed."; info "Install Docker Desktop: https://www.docker.com/products/docker-desktop/"; die "Docker is needed for this."; }
  docker info >/dev/null 2>&1 || die "Docker is installed but not running. Start Docker Desktop (or the Docker service) and run this again."
  docker compose version >/dev/null 2>&1 || die "Docker Compose v2 is needed ('docker compose'). Update Docker Desktop."
  ok "Docker is running"
}

MAKE=""
find_make() { # GNU Make 3.81 or newer (the make that ships with macOS is 3.81)
  local m v
  for m in gmake make; do
    have "$m" || continue
    v="$("$m" --version 2>/dev/null | sed -n 's/^GNU Make \([0-9]*\.[0-9]*\).*/\1/p' | head -1)"
    [ -n "$v" ] || continue
    local maj min; IFS=. read -r maj min <<<"$v"
    if [ "$maj" -gt 3 ] || { [ "$maj" -eq 3 ] && [ "${min:-0}" -ge 81 ]; }; then MAKE="$m"; return 0; fi
  done
  return 1
}
go_ok() {
  have go || return 1
  local v maj min; v="$(go env GOVERSION 2>/dev/null | sed 's/^go//')"
  IFS=. read -r maj min _ <<<"$v"
  [ "${maj:-0}" -gt 1 ] || { [ "${maj:-0}" -eq 1 ] && [ "${min:-0}" -ge 26 ]; }
}
cc_ok() { have cc || have gcc || have clang; }

# The CLI, as a command prefix: either the native binary or a container of the image.
TOOL=()       # e.g. (./bin/tomosu) or (docker run --rm ... image)
HOW=""        # native | docker
get_cli() {
  step "Getting the $BIN_NAME CLI"
  # A binary built from an older commit than this checkout is rebuilt (or skipped for the image), not used silently.
  local stale=0 head=""
  if [ -x "$ROOT/bin/$BIN_NAME" ] && have git; then
    head="$(git -C "$ROOT" rev-parse --short HEAD 2>/dev/null || true)"
    if [ -n "$head" ] && ! "$ROOT/bin/$BIN_NAME" version 2>/dev/null | grep -q "$head"; then stale=1; fi
  fi
  if [ -z "$BUILD" ]; then
    if [ -x "$ROOT/bin/$BIN_NAME" ] && [ "$stale" = 0 ]; then BUILD=native
    elif go_ok && cc_ok && find_make; then BUILD=native
    elif [ "$stale" = 1 ] && ! { have docker && docker info >/dev/null 2>&1; }; then
      warn "bin/$BIN_NAME was built from an older commit than this checkout; using it anyway (rebuild with GNU Make: make build)."
      BUILD=native
    elif have docker && docker info >/dev/null 2>&1; then
      info "Go 1.26+, a C compiler and GNU Make are not all here, so the CLI runs from a Docker image instead."
      BUILD=docker
    else
      warn "Building needs Go 1.26+, a C compiler and GNU Make, or Docker."
      go_ok || brew_or_apt "Go" go golang-go || true
      find_make || brew_or_apt "GNU Make" make make || true
      if go_ok && cc_ok && find_make; then BUILD=native; else die "Install the missing tools above (or Docker), then run this again."; fi
    fi
  fi
  if [ "$BUILD" = native ]; then
    if [ ! -x "$ROOT/bin/$BIN_NAME" ] || { [ "$stale" = 1 ] && go_ok && cc_ok && find_make; }; then
      [ "$stale" = 1 ] && info "bin/$BIN_NAME is older than this checkout; rebuilding."
      find_make || { brew_or_apt "GNU Make" make make || true; find_make || die "GNU Make is needed (on macOS: xcode-select --install; on Debian/Ubuntu: sudo apt-get install -y make)."; }
      go_ok || die "Go 1.26+ is needed: https://go.dev/dl/"
      cc_ok || die "A C compiler is needed (on macOS: xcode-select --install; on Debian/Ubuntu: sudo apt-get install -y build-essential)."
      info "Building with $MAKE deps snapshot (a few minutes the first time)…"
      "$MAKE" deps snapshot >"$WORK/build.log" 2>&1 || { tail -20 "$WORK/build.log"; die "The build failed; the full log is in $WORK/build.log"; }
    fi
    TOOL=("$ROOT/bin/$BIN_NAME"); HOW=native
    ok "CLI ready: bin/$BIN_NAME ($("${TOOL[@]}" version 2>/dev/null | head -1))"
  else
    need_docker
    local built=""; built="$(docker image inspect -f '{{ index .Config.Labels "org.'"$BIN_NAME"'.commit" }}' "$IMAGE" 2>/dev/null || true)"
    if ! docker image inspect "$IMAGE" >/dev/null 2>&1 || { [ -n "$head" ] && [ "$built" != "$head" ]; }; then
      info "Building the Docker image $IMAGE from this checkout (5 to 10 minutes the first time)…"
      docker build --label "org.$BIN_NAME.commit=$head" \
        --build-arg VERSION="$(git -C "$ROOT" describe --tags --always --dirty 2>/dev/null || echo dev)" \
        --build-arg COMMIT="$(git -C "$ROOT" rev-parse --short HEAD 2>/dev/null || echo unknown)" \
        -t "$IMAGE" "$ROOT" >"$WORK/build.log" 2>&1 || { tail -20 "$WORK/build.log"; die "The image build failed; the full log is in $WORK/build.log"; }
    fi
    TOOL=(docker run --rm "$IMAGE"); HOW=docker
    ok "CLI ready: Docker image $IMAGE"
  fi
}

# ---- the code: a folder, a public GitHub repository, or a private one (cloned with your own git access) ----
REPO_DIR=""; REPO_SLUG=""; REPO_REMOTE_ONLY=0
resolve_repo() {
  ask REPO_IN "Your code: a local folder or a GitHub URL" "$CALLER"
  local slug=""
  case "$REPO_IN" in
    https://github.com/*|http://github.com/*|git@github.com:*|github.com/*)
      slug="$(echo "$REPO_IN" | sed -E 's#^(https?://)?(git@)?github\.com[:/]##; s#\.git$##; s#/+$##' | cut -d/ -f1-2)"
      [ -n "$slug" ] && echo "$slug" | grep -q / || die "That does not look like a GitHub repository URL: $REPO_IN"
      REPO_SLUG="$slug"
      if [ -z "$PUBLIC" ] && [ "$MODE" = scan ]; then
        if yesno "Is $slug public?" y; then PUBLIC=yes; else PUBLIC=no; fi
      fi
      if [ "$MODE" = scan ] && [ "$PUBLIC" = yes ]; then REPO_REMOTE_ONLY=1; return; fi
      have git || die "git is needed to clone $slug."
      REPO_DIR="$HOME_DIR/src/${slug#*/}"
      if [ -d "$REPO_DIR/.git" ]; then
        info "Updating $REPO_DIR"; git -C "$REPO_DIR" pull --ff-only -q || warn "Could not update $REPO_DIR; using it as it is."
      else
        info "Cloning $slug into $REPO_DIR (with your own git access)"
        mkdir -p "$HOME_DIR/src"; git clone -q "https://github.com/$slug.git" "$REPO_DIR" || die "Could not clone $slug. For a private repository, check that git can reach it (gh auth login, or an SSH key)."
      fi
      ;;
    *)
      REPO_DIR="$(cd "$CALLER" && cd "${REPO_IN/#\~/$HOME}" 2>/dev/null && pwd)" || die "No such folder: $REPO_IN"
      if have git && git -C "$REPO_DIR" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
        REPO_SLUG="$(git -C "$REPO_DIR" remote get-url origin 2>/dev/null | sed -E 's#^(https?://)?(git@)?[^/:]+[:/]##; s#\.git$##' || true)"
      fi
      ;;
  esac
  [ -n "$REPO_SLUG" ] || REPO_SLUG="local/$(basename "$REPO_DIR")"
  ok "Code: ${REPO_DIR:-$REPO_SLUG} (${REPO_SLUG})"
}

# ======================================================================================
mode_demo() {
  step "The demo: an instrumented shop, its traffic, a Collector and the engine"
  need_docker
  local p busy=""
  if [ "$(docker ps -q --filter "label=com.docker.compose.project=${BIN_NAME}-demo" | wc -l | tr -d ' ')" -gt 0 ]; then
    ok "The demo is already running; bringing it up to date"
  else
    for p in 7600 8000 4317 4318; do port_busy "$p" && busy="$busy $p"; done
    [ -z "$busy" ] || die "These ports are in use:$busy. Stop what uses them (./setup.sh stop stops an engine this script started) and run this again."
  fi
  info "Starting it (5 to 10 minutes the first time)…"
  TOMOSU_VERSION="$(git -C "$ROOT" describe --tags --always --dirty 2>/dev/null || echo dev)" \
  TOMOSU_COMMIT="$(git -C "$ROOT" rev-parse --short HEAD 2>/dev/null || echo unknown)" \
  "${COMPOSE[@]}" up -d --build >"$WORK/demo.log" 2>&1 || { tail -20 "$WORK/demo.log"; die "The demo did not start; the log is in $WORK/demo.log"; }
  info "Waiting for the console…"
  wait_http "http://localhost:7600/api/runtime/status" 600 || die "The console did not answer on :7600. See: docker compose -f demo/docker-compose.yml logs engine"
  ok "Console: http://localhost:7600"
  info "Give it a minute of traffic, then look at Runtime (services linked to code) and Findings."
  open_url "http://localhost:7600"
  echo "demo" >"$WORK/last-mode"
  printf '\n%sNext%s\n' "$B" "$N"
  info "Scan the same code from the terminal: ${COMPOSE[*]} run --rm --entrypoint $BIN_NAME engine scan /src/shop"
  info "Your own code:   ./setup.sh scan      Your own services:   ./setup.sh engine"
  info "Stop the demo:   ./setup.sh stop      (its data is kept)"
}

# ======================================================================================
mode_scan() {
  step "Scan your code"
  resolve_repo
  get_cli
  local args=() pdf_host="" out=""
  if [ -n "$PDF" ]; then pdf_host="$(cd "$CALLER" && cd "$(dirname "${PDF/#\~/$HOME}")" && pwd)/$(basename "$PDF")" || die "No such folder for the PDF: $(dirname "$PDF")"; fi
  if [ "$REPO_REMOTE_ONLY" = 1 ]; then
    args=(scan --github "$REPO_SLUG" --public)
    info "Scanning $REPO_SLUG straight from GitHub (downloaded, scanned, deleted)…"
    if [ "$HOW" = docker ]; then
      if [ -n "$pdf_host" ]; then args+=(--pdf "/out/$(basename "$pdf_host")"); TOOL=(docker run --rm -v "$(dirname "$pdf_host"):/out" "$IMAGE"); fi
    else
      [ -n "$pdf_host" ] && args+=(--pdf "$pdf_host")
    fi
  else
    if [ "$HOW" = docker ]; then
      args=(scan /src)
      local mounts=(-v "$REPO_DIR:/src:ro")
      if [ -n "$pdf_host" ]; then mounts+=(-v "$(dirname "$pdf_host"):/out"); args+=(--pdf "/out/$(basename "$pdf_host")"); fi
      TOOL=(docker run --rm "${mounts[@]}" "$IMAGE")
    else
      args=(scan "$REPO_DIR")
      [ -n "$pdf_host" ] && args+=(--pdf "$pdf_host")
    fi
    info "Scanning ${REPO_DIR}…"
  fi
  out="$WORK/last-scan.txt"
  set +e; "${TOOL[@]}" "${args[@]}" | tee "$out"; local rc=${PIPESTATUS[0]}; set -e
  [ "$rc" = 0 ] || [ "$rc" = 1 ] || die "The scan failed (exit $rc). Output: $out"
  ok "Scan finished; the output is also in $out"
  [ -n "$pdf_host" ] && [ -f "$pdf_host" ] && ok "PDF report: $pdf_host" && open_url "$pdf_host"
  echo "scan" >"$WORK/last-mode"
  printf '\n%sNext%s\n' "$B" "$N"
  if [ "$HOW" = native ]; then
    info "Explain a finding:  bin/$BIN_NAME explain <finding-id> ${REPO_DIR}"
    info "Only your branch:   bin/$BIN_NAME scan ${REPO_DIR:-.} --diff origin/main"
  fi
  info "See it with production data:  ./setup.sh engine --repo ${REPO_IN}"
}

# ======================================================================================
mode_engine() {
  step "Run the engine for your services"
  resolve_repo
  [ -n "$REPO_DIR" ] || die "The engine needs a local copy of the code."
  ask SERVICE "Service name your app reports (OTEL_SERVICE_NAME)" "$(basename "$REPO_DIR")"
  ask ENVIRONMENT "Environment (deployment.environment.name)" "dev"
  if [ -z "$NETWORK" ]; then
    if yesno "Will apps or a Collector on other machines or containers send telemetry here?" n; then NETWORK=yes; else NETWORK=no; fi
  fi
  if [ -z "$COLLECTOR" ]; then
    if yesno "Do you already run an OpenTelemetry Collector?" n; then COLLECTOR=yes; else COLLECTOR=no; fi
  fi
  if [ -z "$MODEL" ] && [ "$INTERACTIVE" = 1 ] && [ "$ASSUME_YES" = 0 ]; then
    info "Optional: $DISPLAY Agent explains findings and drafts fixes with your own model. Your code goes only to that provider."
    ask MODEL "Model provider: none, anthropic, openai, gemini or ollama" "none"
  fi
  MODEL="${MODEL:-none}"
  case "$MODEL" in none|anthropic|openai|gemini|ollama) ;; *) die "Unknown model provider: $MODEL (none, anthropic, openai, gemini, ollama)";; esac

  UI_PORT="${UI_PORT:-7600}"; GRPC_PORT="${GRPC_PORT:-4317}"; HTTP_PORT="${HTTP_PORT:-4318}"
  stop_engine quiet
  local p busy=""
  for p in "$UI_PORT" "$GRPC_PORT" "$HTTP_PORT"; do port_busy "$p" && busy="$busy $p"; done
  if [ -n "$busy" ]; then
    warn "Ports in use:$busy (the demo uses 7600, 4317 and 4318)."
    if yesno "Use 7610, 14317 and 14318 instead?" y; then UI_PORT=7610; GRPC_PORT=14317; HTTP_PORT=14318
    else die "Free the ports (./setup.sh stop stops the demo) or pass --ui-port, --grpc-port and --http-port."; fi
    for p in "$UI_PORT" "$GRPC_PORT" "$HTTP_PORT"; do port_busy "$p" && die "Port $p is in use too; pass --ui-port, --grpc-port and --http-port."; done
  fi

  get_cli

  # Settings the engine reads from the folder it starts in: the model, never printed, readable only by you.
  local envf="$WORK/.env"
  umask 077; : >"$envf"
  if [ "$MODEL" != none ]; then
    local keyvar="" key=""
    case "$MODEL" in anthropic) keyvar=ANTHROPIC_API_KEY ;; openai) keyvar=OPENAI_API_KEY ;; gemini) keyvar=GEMINI_API_KEY ;; esac
    if [ -n "$keyvar" ]; then
      if [ -n "$MODEL_KEY_ENV" ]; then key="${!MODEL_KEY_ENV:-}"
      elif [ -n "${!keyvar:-}" ]; then key="${!keyvar}"
      elif [ "$INTERACTIVE" = 1 ]; then read -r -s -p "  $keyvar (input hidden): " key; echo
      fi
      [ -n "$key" ] || die "No key for $MODEL. Set $keyvar, or pass --model-key-env VAR."
      printf '%s=%s\n' "$keyvar" "$key" >>"$envf"
    fi
    local defmodel=""
    case "$MODEL" in anthropic) defmodel=claude-sonnet-5-5 ;; openai) defmodel=gpt-5.2 ;; gemini) defmodel=gemini-3.8-flash ;; esac
    ask MODEL_NAME "Model name" "$defmodel"
    [ -n "$MODEL_NAME" ] || die "A model name is needed for $MODEL (for Ollama, one you have pulled, e.g. ollama list)."
    local px; px="$(brand env_prefix)"
    printf '%sLLM_ENABLED=true\n%sLLM_PROVIDER=%s\n%sLLM_MODEL=%s\n' "$px" "$px" "$MODEL" "$px" "$MODEL_NAME" >>"$envf"
    ok "Model: $MODEL, $MODEL_NAME (settings in $envf, readable only by you)"
  fi
  umask 022

  # A token collectors must send when the engine listens beyond this computer.
  local listen=127.0.0.1 tokenf="" token=""
  if [ "$NETWORK" = yes ]; then
    listen=0.0.0.0; tokenf="$WORK/ingest-token"
    # 20 random bytes as hex (od reads exactly that much, so nothing is cut off mid-pipe)
    [ -s "$tokenf" ] || { umask 077; od -An -tx1 -N20 /dev/urandom | tr -d ' \n' >"$tokenf"; umask 022; }
    token="$(cat "$tokenf")"
  fi

  # The code index: the engine matches it to your telemetry on service name and commit.
  local commit="" version=""
  if have git && git -C "$REPO_DIR" rev-parse HEAD >/dev/null 2>&1; then commit="$(git -C "$REPO_DIR" rev-parse HEAD)"; fi
  version="${commit:-dev}"
  step "Indexing $SERVICE"
  local repo_name; repo_name="$(basename "$REPO_DIR")"
  if [ "$HOW" = native ]; then
    mkdir -p "$DATA/indexes"
    "${TOOL[@]}" index "$REPO_DIR" --repo "$REPO_SLUG" ${commit:+--commit "$commit"} --service "$SERVICE" --version "$version" --out "$DATA/indexes/$SERVICE.json" >"$WORK/index.log" 2>&1 \
      || { tail -10 "$WORK/index.log"; die "Indexing failed; see $WORK/index.log"; }
  else
    docker volume create "$VOLUME" >/dev/null
    docker run --rm -v "$VOLUME:/data" -v "$REPO_DIR:/src/$repo_name:ro" "$IMAGE" index "/src/$repo_name" --repo "$REPO_SLUG" ${commit:+--commit "$commit"} --service "$SERVICE" --version "$version" --out "/data/indexes/$SERVICE.json" >"$WORK/index.log" 2>&1 \
      || { tail -10 "$WORK/index.log"; die "Indexing failed; see $WORK/index.log"; }
  fi
  ok "Code index for $SERVICE at ${commit:0:12}"

  step "Starting the engine"
  local url="http://127.0.0.1:$UI_PORT"
  if [ "$HOW" = native ]; then
    local args=(run --data-dir "$DATA" --index-dir "$DATA/indexes" --listen "$listen" --otlp-grpc-port "$GRPC_PORT" --otlp-http-port "$HTTP_PORT" --ui "127.0.0.1:$UI_PORT" --source "$REPO_SLUG=$REPO_DIR")
    [ -n "$tokenf" ] && args+=(--ingest-token-file "$tokenf")
    # cd first, on its own: "cd && cmd &" would background the whole list, and $! would be a subshell, not the engine
    (cd "$WORK" || exit 1; nohup "${TOOL[@]}" "${args[@]}" >"$WORK/engine.log" 2>&1 & echo $! >"$WORK/engine.pid")
    echo native >"$WORK/engine.how"
  else
    local bind=127.0.0.1; [ "$NETWORK" = yes ] && bind=0.0.0.0
    local dargs=(-d --name "$CONTAINER" --restart unless-stopped -p "127.0.0.1:$UI_PORT:7600" -p "$bind:$GRPC_PORT:4317" -p "$bind:$HTTP_PORT:4318"
      -v "$VOLUME:/data" -v "$REPO_DIR:/src/$repo_name:ro" -w /data --env-file "$envf")
    local cargs=(run --listen 0.0.0.0 --ui 0.0.0.0:7600 --local-console --data-dir /data --index-dir /data/indexes --source "$REPO_SLUG=/src/$repo_name")
    if [ -n "$tokenf" ]; then dargs+=(-v "$tokenf:/run/ingest-token:ro"); cargs+=(--ingest-token-file /run/ingest-token); fi
    docker rm -f "$CONTAINER" >/dev/null 2>&1 || true
    docker run "${dargs[@]}" "$IMAGE" "${cargs[@]}" >/dev/null
    echo docker >"$WORK/engine.how"
  fi
  echo "$UI_PORT" >"$WORK/engine.port"
  wait_http "$url/api/runtime/status" 90 || die "The engine did not answer on :$UI_PORT. Log: $( [ "$HOW" = native ] && echo "$WORK/engine.log" || echo "docker logs $CONTAINER")"
  ok "Engine running ($HOW): console $url, OTLP on $GRPC_PORT (gRPC) and $HTTP_PORT (HTTP)"

  # Open the console, unlocked for changes when the engine printed a one-time link.
  local unlock=""
  if [ "$HOW" = native ]; then unlock="$(grep -o 'http://127\.0\.0\.1:[0-9]*/unlock/[A-Za-z0-9_-]*' "$WORK/engine.log" | tail -1 || true)"
  else unlock="$(docker logs "$CONTAINER" 2>&1 | grep -o 'http://[0-9.]*:7600/unlock/[A-Za-z0-9_-]*' | tail -1 | sed "s#http://[0-9.]*:7600#$url#" || true)"; fi
  open_url "${unlock:-$url}"

  # Your telemetry settings, ready to paste.
  write_telemetry_settings "$listen" "$token" "$commit"

  if [ -z "$GITHUB" ] && [ "$INTERACTIVE" = 1 ] && [ "$ASSUME_YES" = 0 ]; then
    if yesno "Connect GitHub now (your own GitHub App, for sign-in and fix pull requests)?" n; then GITHUB=yes; fi
  fi
  if [ "$GITHUB" = yes ]; then open_url "$url/connect/github"; ok "Opened Connect GitHub: $url/connect/github"; fi

  echo "engine" >"$WORK/last-mode"
  step "What is left"
  engine_cli health --engine "$url" 2>/dev/null | sed 's/^/    /' || true
  printf '\n%sNext%s\n' "$B" "$N"
  if [ "$COLLECTOR" = yes ]; then info "1. Add $WORK/collector-exporter.yaml to your Collector, next to your current backend."
  else info "1. Start your app with the variables in $WORK/app.env (export them, or put them in your app's .env)."; fi
  info "2. Your app's code needs OpenTelemetry: see docs/setup.md, or ask Claude with the prompt on tomosu.ai/docs/get-started/work-with-claude."
  info "3. Check: ./setup.sh status       Stop: ./setup.sh stop"
}

engine_cli() { # run the CLI against the running engine (native binary, or inside the container)
  if [ "$(cat "$WORK/engine.how" 2>/dev/null)" = docker ]; then
    local a=() x; for x in "$@"; do a+=("${x//127.0.0.1:$UI_PORT/127.0.0.1:7600}"); done
    docker exec "$CONTAINER" "$BIN_NAME" "${a[@]}"
  else "$ROOT/bin/$BIN_NAME" "$@"; fi
}

write_telemetry_settings() {
  local listen="$1" token="$2" commit="$3" host="127.0.0.1"
  if [ "$listen" = 0.0.0.0 ]; then
    host="$( (ipconfig getifaddr en0 2>/dev/null || hostname -I 2>/dev/null | awk '{print $1}' || true) | head -1)"; host="${host:-<this computer>}"
  fi
  {
    echo "# $DISPLAY engine: add this exporter to your Collector, in every pipeline, next to your current backend."
    echo "# The small queue and short retries are deliberate: a stopped or busy engine never slows your pipeline."
    echo "exporters:"
    echo "  otlp/engine:"
    echo "    endpoint: $host:$GRPC_PORT"
    echo "    tls: { insecure: true }"
    [ -n "$token" ] && echo "    headers: { authorization: \"Bearer $token\" }"
    echo "    compression: gzip"
    echo "    timeout: 2s"
    echo "    sending_queue: { enabled: true, num_consumers: 2, queue_size: 100 }"
    echo "    retry_on_failure: { enabled: true, initial_interval: 1s, max_interval: 2s, max_elapsed_time: 5s }"
    echo "# then, for example:"
    echo "#   traces:  { exporters: [your-backend, otlp/engine] }"
    echo "#   metrics: { exporters: [your-backend, otlp/engine] }"
    echo "#   logs:    { exporters: [your-backend, otlp/engine] }"
  } >"$WORK/collector-exporter.yaml"
  {
    echo "# $DISPLAY engine: environment for your app's OpenTelemetry SDK (straight to the engine, no Collector)."
    echo "OTEL_SERVICE_NAME=$SERVICE"
    echo "OTEL_EXPORTER_OTLP_ENDPOINT=http://$host:$HTTP_PORT"
    echo "OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf"
    [ -n "$token" ] && echo "OTEL_EXPORTER_OTLP_HEADERS=authorization=Bearer%20$token"
    echo "# service.version must be the commit that is running, so the engine can match it to the code index."
    echo "OTEL_RESOURCE_ATTRIBUTES=service.version=${commit:-<git commit>},deployment.environment.name=$ENVIRONMENT"
  } >"$WORK/app.env"
  chmod 600 "$WORK/collector-exporter.yaml" "$WORK/app.env"
  ok "Telemetry settings: $WORK/$( [ "$COLLECTOR" = yes ] && echo collector-exporter.yaml || echo app.env )"
}

# ======================================================================================
stop_engine() {
  local quiet="${1:-}" how; how="$(cat "$WORK/engine.how" 2>/dev/null || true)"
  if [ "$how" = native ] && [ -s "$WORK/engine.pid" ]; then
    local pid; pid="$(cat "$WORK/engine.pid")"
    if kill -0 "$pid" 2>/dev/null; then
      kill "$pid" 2>/dev/null || true
      local i=0; while kill -0 "$pid" 2>/dev/null && [ "$i" -lt 20 ]; do sleep 0.5; i=$((i + 1)); done   # it shuts down gracefully
      kill -0 "$pid" 2>/dev/null && kill -9 "$pid" 2>/dev/null || true
      [ -n "$quiet" ] || ok "Stopped the engine (pid $pid)"
    fi
    rm -f "$WORK/engine.pid"
  elif [ "$how" = docker ] && docker ps -a --format '{{.Names}}' 2>/dev/null | grep -qx "$CONTAINER"; then
    docker rm -f "$CONTAINER" >/dev/null && { [ -n "$quiet" ] || ok "Stopped the engine container (its data is kept in the $VOLUME volume)"; }
  fi
  [ -n "$quiet" ] || true
}

mode_stop() {
  step "Stopping what this script started"
  stop_engine
  if have docker && [ "$(docker ps -q --filter "label=com.docker.compose.project=${BIN_NAME}-demo" 2>/dev/null | wc -l | tr -d ' ')" -gt 0 ]; then
    if [ "$STOP_ALL" = 1 ] || yesno "Stop the demo too? (its data is kept)" n; then
      "${COMPOSE[@]}" stop >/dev/null 2>&1 && ok "Stopped the demo (start it again with ./setup.sh demo)"
    else info "The demo is still running (./setup.sh stop --all stops it too)."; fi
  fi
  ok "Done. Nothing was deleted: $HOME_DIR keeps your data and settings."
}

mode_status() {
  step "Status"
  local port; port="$(cat "$WORK/engine.port" 2>/dev/null || echo 7600)"
  UI_PORT="$port"
  if curl -fsS -o /dev/null "http://127.0.0.1:$port/api/runtime/status" 2>/dev/null; then
    ok "Engine answering: http://127.0.0.1:$port ($(cat "$WORK/engine.how" 2>/dev/null || echo "started elsewhere"))"
    if [ -f "$WORK/engine.how" ]; then engine_cli health --engine "http://127.0.0.1:$port" 2>/dev/null | sed 's/^/    /' || true; fi
  else
    warn "No engine on :$port"
  fi
  if have docker && [ "$(docker ps -q --filter "label=com.docker.compose.project=${BIN_NAME}-demo" 2>/dev/null | wc -l | tr -d ' ')" -gt 0 ]; then ok "The demo is running: http://localhost:7600"; fi
  [ -f "$WORK/last-scan.txt" ] && info "Last scan: $WORK/last-scan.txt"
  [ -f "$WORK/app.env" ] && info "Telemetry settings: $WORK/app.env and $WORK/collector-exporter.yaml"
  return 0
}

# ======================================================================================
mkdir -p "$WORK"
have curl || die "curl is needed."
printf '%s%s setup%s %s(./setup.sh --help for every option)%s\n' "$B" "$DISPLAY" "$N" "$D" "$N"
if [ -z "$MODE" ]; then
  if [ "$INTERACTIVE" = 0 ]; then usage; exit 2; fi
  echo
  echo "  1) Try the demo            five minutes, nothing to configure (needs Docker)"
  echo "  2) Scan my code            a folder or a GitHub repository"
  echo "  3) Run the engine          the console and OpenTelemetry, for my services"
  echo "  4) Status   5) Stop"
  read -r -p "  Choose 1-5 [1]: " pick
  case "${pick:-1}" in 1) MODE=demo ;; 2) MODE=scan ;; 3) MODE=engine ;; 4) MODE=status ;; 5) MODE=stop ;; *) die "Choose 1 to 5." ;; esac
fi
case "$MODE" in
  demo) mode_demo ;;
  scan) mode_scan ;;
  engine) mode_engine ;;
  status) mode_status ;;
  stop) mode_stop ;;
esac
