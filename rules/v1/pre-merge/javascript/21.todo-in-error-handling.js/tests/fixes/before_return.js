const db = require("./db");

function save(order) {
  try {
    db.insert(order);
  } catch (error) {
    // TODO: retry with backoff
    return false;
  }
  return true;
}
