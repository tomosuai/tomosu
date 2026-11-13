import fs from "fs";
import bcrypt from "bcrypt";

export async function readConfig(path) {
  const raw = fs.readFileSync(path, "utf8"); // expect-finding
  return JSON.parse(raw);
}

export async function signUp(password) {
  return bcrypt.hashSync(password, 10); // expect-finding
}
