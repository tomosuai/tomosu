import axios from "axios";

export async function stock(sku) {
  try {
    return (await axios.get(`/stock/${sku}`, { timeout: 2000 })).data;
  } catch (err) { return null; }
}
