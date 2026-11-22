import { readFileSync, writeFileSync } from "node:fs";

// A build step run once from the command line: blocking here holds up nobody.
async function main() {
  const pages = JSON.parse(readFileSync("pages.json", "utf8"));
  writeFileSync("index.json", JSON.stringify(pages.map((p) => p.slug)));
}

main();
