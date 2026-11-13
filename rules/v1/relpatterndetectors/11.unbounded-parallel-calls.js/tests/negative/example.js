import axios from "axios";
import pLimit from "p-limit";

const limit = pLimit(10);

export async function enrichAll(ids) {
  const results = await Promise.all(
    ids.map((id) => limit(() => axios.get(`https://catalog.internal/${id}`, { timeout: 1000 }))),
  );
  return results.map((r) => r.data);
}

export async function pair(a, b) {
  return Promise.all([a, b]);
}
