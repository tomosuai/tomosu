import axios from "axios";

export async function submit(payload) {
  for (let attempt = 0; attempt < 5; attempt++) {
    try {
      const res = await axios.put("https://forms.internal/submit", payload, { timeout: 5000 });
      return res.data;
    } catch (err) {
      if (err.response && err.response.status < 500 && err.response.status !== 429) {
        throw err;
      }
      await new Promise((r) => setTimeout(r, 2 ** attempt * 100));
    }
  }
  throw new Error("submit failed");
}
