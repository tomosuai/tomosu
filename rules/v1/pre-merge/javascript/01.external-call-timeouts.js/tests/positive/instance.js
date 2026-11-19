// check: 01.external-call-timeouts.js
// An instance created without a timeout configures nothing, so every call
// through it can still hang.
import axios from "axios";

const bare = axios.create({ baseURL: "https://pricing.internal" });

export async function quote(sku) {
  const { data } = await bare.get(`/quote/${sku}`); // expect-finding
  return data;
}
