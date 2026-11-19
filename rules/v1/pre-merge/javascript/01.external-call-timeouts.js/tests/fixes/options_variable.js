export async function load(url, options) {
  const res = await fetch(url, options);
  return res.json();
}
