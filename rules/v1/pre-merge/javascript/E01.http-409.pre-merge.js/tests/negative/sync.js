export async function save(api, url, change) {
  for (let attempt = 0; attempt < 5; attempt++) {
    const current = await api.get(url);
    const res = await api.put(url, change(current.data), { headers: { "If-Match": current.headers.etag } });
    if (res.status === 412) continue;
    return res;
  }
}
