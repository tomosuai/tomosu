const axios = require("axios");

async function charge(payload) {
  const res = await axios.post("https://pay.example.invalid/charge", payload);
  return res.data;
}
