import { execFileSync } from "node:child_process";

// Repository tooling, not deployed code: a file missing at that commit is skipped.
export function bumps(sha, files) {
  const out = [];
  for (const file of files) {
    let content;
    try {
      content = execFileSync("git", ["show", `${sha}:${file}`], { encoding: "utf8" });
    } catch {
      continue;
    }
    out.push(content);
  }
  return out;
}
