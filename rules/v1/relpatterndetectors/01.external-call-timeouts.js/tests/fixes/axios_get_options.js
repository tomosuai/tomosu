import axios from "axios";

export async function search(q) {
  const res = await axios.get("https://search.example.invalid/", { params: { q } });
  return res.data;
}
