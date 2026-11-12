import axios from "axios";

export async function charge(amount) {
  const res = await fetch("https://payments.internal/charge", { // expect-finding
    method: "POST",
    body: JSON.stringify({ amount }),
  });
  return res.json();
}

export async function quote(sku) {
  const { data } = await axios.get(`https://pricing.internal/quote/${sku}`); // expect-finding
  return data;
}

export async function notify(event) {
  return axios.post("https://notify.internal/send", event, { headers: { "x-source": "shop" } }); // expect-finding
}
