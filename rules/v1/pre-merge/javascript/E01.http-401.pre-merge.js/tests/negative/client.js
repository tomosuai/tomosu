export async function getProfile(api, url) {
  let refreshed = false;
  while (true) {
    const res = await fetch(url, { headers: { Authorization: `Bearer ${api.token}` }, signal: AbortSignal.timeout(5000) });
    if (res.status === 401 && !refreshed) {
      api.token = await api.refreshToken();
      refreshed = true;
      continue;
    }
    return res.json();
  }
}
