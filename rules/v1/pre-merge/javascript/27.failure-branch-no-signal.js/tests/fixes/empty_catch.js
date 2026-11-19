const axios = require("axios");

async function notify(user) {
  try {
    await axios.post("https://hooks.example.invalid/notify", { user }, { timeout: 3000 });
  } catch (e) {}
}

module.exports = { notify };
