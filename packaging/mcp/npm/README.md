# __DISPLAY__ MCP server

Everything the __DISPLAY__ console and CLI do, as tools for your AI assistant: scan code for reliability risks, read production from OpenTelemetry (or Datadog), see both linked, and apply drop-in fixes after you confirm.

```bash
claude mcp add __BINARY__ -- npx -y @__PRODUCT__/mcp
```

Cursor, VS Code, Claude Desktop and other clients: start the command `npx -y @__PRODUCT__/mcp`.

The engine runs inside the server, on your computer. Your code never leaves it. The first start downloads the signed `__BINARY__` release for your computer from GitHub, checks it against the SHA-256 this package was published with, and keeps it in `__CONFIG_DIR__/mcp-bin`.

A team engine instead: `npx -y @__PRODUCT__/mcp --engine https://engine.example.com --scope write`, with the access key in `__ENV_PREFIX__UI_TOKEN`.

Documentation: https://github.com/__REPO__/blob/main/docs/mcp.md
