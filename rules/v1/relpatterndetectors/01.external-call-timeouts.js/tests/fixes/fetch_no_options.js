export async function rates() {
  const res = await fetch("https://fx.example.invalid/rates");
  return res.json();
}
