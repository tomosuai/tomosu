import axios from "axios";

export async function enrichAll(ids) {
  const results = await Promise.all( // expect-finding
    ids.map((id) => axios.get(`https://catalog.internal/${id}`, { timeout: 1000 })),
  );
  return results.map((r) => r.data);
}
