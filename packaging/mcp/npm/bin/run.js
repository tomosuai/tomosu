#!/usr/bin/env node
// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: Apache-2.0

// Starts the __DISPLAY__ MCP server: `__BINARY__ mcp`, from the signed release
// for this computer. The first start downloads that release from GitHub,
// checks it against the SHA-256 written into this file when the release
// was built (the same sums as the release's checksums.txt), and keeps it in
// __CONFIG_DIR__/mcp-bin/<version>; later starts use it directly.
// Standard output belongs to the MCP protocol: every message here goes to
// standard error.
//
// __ENV_PREFIX__BIN=/path/to/__BINARY__ uses a binary you already have instead.

"use strict";
const crypto = require("crypto");
const fs = require("fs");
const https = require("https");
const os = require("os");
const path = require("path");
const { spawn, spawnSync } = require("child_process");

const VERSION = "__VERSION__";
const BINARY = "__BINARY__";
const REPO = "__REPO__"; // owner/name on GitHub
const CONFIG_DIR = "__CONFIG_DIR__".replace(/^~/, os.homedir());
// SHA-256 of each release tarball, filled in by scripts/mcp-packages.sh.
const SHA256 = {
  darwin_arm64: "__SHA_darwin_arm64__",
  darwin_amd64: "__SHA_darwin_amd64__",
  linux_arm64: "__SHA_linux_arm64__",
  linux_amd64: "__SHA_linux_amd64__",
};
const TIMEOUT_MS = 60000; // a download that stalls this long fails instead of hanging

function log(msg) {
  process.stderr.write(`${BINARY}: ${msg}\n`);
}

function target() {
  const osName = { darwin: "darwin", linux: "linux" }[process.platform];
  const arch = { x64: "amd64", arm64: "arm64" }[process.arch];
  if (!osName || !arch) {
    log(`there is no release for ${process.platform}/${process.arch} yet. On Windows, use WSL or Docker: docker run -i --rm __IMAGE__ mcp`);
    process.exit(1);
  }
  return { osName, arch };
}

function get(url, redirects = 5) {
  return new Promise((resolve, reject) => {
    https
      .get(url, { headers: { "User-Agent": `${BINARY}-mcp/${VERSION}` } }, (res) => {
        if ([301, 302, 303, 307, 308].includes(res.statusCode) && res.headers.location && redirects > 0) {
          res.resume();
          resolve(get(new URL(res.headers.location, url).toString(), redirects - 1));
          return;
        }
        if (res.statusCode !== 200) {
          res.resume();
          reject(new Error(`${url} answered ${res.statusCode}`));
          return;
        }
        const chunks = [];
        res.on("data", (c) => chunks.push(c));
        res.on("end", () => resolve(Buffer.concat(chunks)));
        res.on("error", reject);
      })
      .on("error", reject)
      .setTimeout(TIMEOUT_MS, function () {
        this.destroy(new Error(`${url} stalled for ${TIMEOUT_MS / 1000} s`));
      });
  });
}

async function install(dest) {
  const { osName, arch } = target();
  const name = `${BINARY}_${VERSION}_${osName}_${arch}`;
  const base = `https://github.com/${REPO}/releases/download/${VERSION}`;
  log(`downloading ${name}.tar.gz (first start only)`);
  let tarball;
  try {
    tarball = await get(`${base}/${name}.tar.gz`);
  } catch (err) {
    throw new Error(`${err.message}. The first start needs to reach github.com; or set __ENV_PREFIX__BIN to a __BINARY__ you have.`);
  }
  const got = crypto.createHash("sha256").update(tarball).digest("hex");
  if (got !== SHA256[`${osName}_${arch}`]) {
    throw new Error(`checksum mismatch for ${name}.tar.gz: the download was not used`);
  }
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), `${BINARY}-mcp-`));
  try {
    const file = path.join(tmp, `${name}.tar.gz`);
    fs.writeFileSync(file, tarball);
    const r = spawnSync("tar", ["-xzf", file, "-C", tmp], { stdio: ["ignore", "ignore", "inherit"] });
    if (r.status !== 0) throw new Error("could not unpack the release (is tar installed?)");
    fs.mkdirSync(path.dirname(dest), { recursive: true, mode: 0o700 });
    // Each process writes its own file and renames it into place, so clients that
    // start several servers at once (Claude Desktop does) never run a half-written one.
    const part = `${dest}.${process.pid}.part`;
    fs.copyFileSync(path.join(tmp, name, BINARY), part);
    fs.chmodSync(part, 0o755);
    fs.renameSync(part, dest);
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
}

async function main() {
  let bin = process.env["__ENV_PREFIX__BIN"];
  if (!bin) {
    bin = path.join(CONFIG_DIR, "mcp-bin", VERSION, BINARY);
    if (!fs.existsSync(bin)) await install(bin);
  }
  // The protocol is relayed through process.stdin and process.stdout, not
  // by handing the child our file descriptors: Claude Desktop runs this in an
  // Electron utility process, whose descriptor 0 is always empty and whose
  // process.stdin and process.stdout carry the messages.
  const child = spawn(bin, ["mcp", ...process.argv.slice(2)], { stdio: ["pipe", "pipe", "inherit"] });
  process.stdin.pipe(child.stdin);
  child.stdout.pipe(process.stdout);
  child.stdin.on("error", () => {}); // the child exited first; its exit code is reported below
  for (const sig of ["SIGINT", "SIGTERM", "SIGHUP"]) {
    process.on(sig, () => child.kill(sig));
  }
  // "close" comes after the child's output has been read; exit once it is written.
  child.on("close", (code, signal) => process.stdout.write("", () => process.exit(signal ? 1 : code ?? 0)));
  child.on("error", (err) => {
    log(err.message);
    process.exit(1);
  });
}

main().catch((err) => {
  log(err.message);
  process.exit(1);
});
