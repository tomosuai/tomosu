import http from "node:http";

// Local helpers: an ephemeral port for a child process and a loopback-only
// OAuth callback. Nothing routes production traffic to them.
export function startRelay(): Promise<http.Server> {
  const server = http.createServer((req, res) => res.end("ok"));
  return new Promise((resolve) => server.listen(0, "127.0.0.1", () => resolve(server)));
}

export function waitForCallback(port: number): http.Server {
  const server = http.createServer((req, res) => res.end("You can close this tab."));
  server.listen(port, "localhost");
  return server;
}

export function startProbe(): http.Server {
  const server = http.createServer();
  server.listen({ port: 0, host: "127.0.0.1" });
  return server;
}
