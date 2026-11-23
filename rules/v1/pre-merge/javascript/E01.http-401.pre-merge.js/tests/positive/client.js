export async function getProfile(api, url) {
  while (true) { // expect-finding
    const res = await fetch(url, { headers: { Authorization: `Bearer ${api.token}` } });
    if (res.status === 401) {
      api.token = await api.refreshToken();
      continue;
    }
    return res.json();
  }
}
