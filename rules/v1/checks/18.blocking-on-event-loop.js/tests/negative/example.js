import fs from "fs";
import bcrypt from "bcrypt";

// Startup work runs before any request is being served.
const defaults = JSON.parse(fs.readFileSync("./defaults.json", "utf8"));

export async function readConfig(path) {
  const raw = await fs.promises.readFile(path, "utf8");
  return JSON.parse(raw);
}

export async function signUp(password) {
  return bcrypt.hash(password, 10);
}

export function readConfigAtBoot(path) {
  return JSON.parse(fs.readFileSync(path, "utf8"));
}

export { defaults };
