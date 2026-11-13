export async function createOrder(body: unknown) {
  const res = await fetch("https://orders.example.invalid/orders", {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify(body),
  })
  return res.json()
}
