# Changelog

All notable changes to Tomosu are listed here. Versions follow [Semantic Versioning](https://semver.org/);
before 1.0, a minor version may change behaviour (see [docs/SECURITY.md](docs/SECURITY.md) for which
versions get fixes). Release notes with install and verification steps are on each
[GitHub Release](https://github.com/tomosuai/tomosu/releases).

## [Unreleased]

### 0.1.0: first public release

- **Pre-merge scanning** of Python, JavaScript, TypeScript, Go and Rust against the deterministic
  rules matrix, with drop-in fixes where a safe one exists (`tomosu scan`, `tomosu fix`).
- **Runtime**: the engine takes OpenTelemetry (OTLP/gRPC and HTTP) from any language, links
  production signals to the code that causes them, and shows both in the local console.
- **MCP server** (`tomosu mcp`) for Claude Code, Claude Desktop, Cursor, VS Code and other MCP
  clients; changes wait for the person's yes.
- **Install** from GitHub Releases (macOS and Linux, amd64 and arm64), `install.sh`, Homebrew
  (`tomosuai/tap/tomosu`), npm (`@tomosu/mcp`), the `ghcr.io/tomosuai/tomosu` image and a Claude
  Desktop extension (`.mcpb`).
- **Supply chain**: checksums and build provenance attestations for the tarballs; SBOM,
  provenance and a keyless cosign signature for the image; npm provenance.
- **Licensing**: the engine is AGPL-3.0-only with additional terms; the rules, the GitHub Action,
  the demo, the docs, the install packages and the scripts are Apache-2.0 ([NOTICE](NOTICE)).

The history before this release comes from a private repository: pull request and issue numbers in
older commit messages refer to that repository, not this one.
