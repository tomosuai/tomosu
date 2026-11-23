export async function save(url, body) {
  while (true) { // expect-finding
    const res = await fetch(url, { method: "PUT", body });
    if (res.status === 409) {
      await new Promise((r) => setTimeout(r, 500));
      continue;
    }
    return res;
  }
}
