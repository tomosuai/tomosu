export function startCleanup(cache) {
  setInterval(() => cache.clear(), 60000);
}
