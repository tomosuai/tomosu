const fs = require("fs/promises");

async function loadConfig(path) {
  try {
    return JSON.parse(await fs.readFile(path, "utf8"));
  } catch ({ message }) {}
}
