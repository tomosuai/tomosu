import axios from "axios";

const bare = axios.create({ baseURL: "https://pricing.internal" });

export async function quote(sku) {
  const { data } = await bare.get(`/quote/${sku}`);
  return data;
}
