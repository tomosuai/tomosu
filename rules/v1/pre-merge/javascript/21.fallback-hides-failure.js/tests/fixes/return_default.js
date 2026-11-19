import axios from "axios";

export async function price(sku) {
  try {
    const res = await axios.get(`/prices/${sku}`, { timeout: 2000 });
    return res.data.price;
  } catch (err) {
    return 0;
  }
}
