export function startAutosave(store, savingRef) {
  return setInterval(async () => {
    if (document.hidden) return;
    if (savingRef.current) return;
    savingRef.current = true;
    try {
      await store.flush();
    } finally {
      savingRef.current = false;
    }
  }, 10000);
}

let inFlight = false;

export function startPoller(poll) {
  return window.setInterval(async () => {
    if (inFlight) {
      return;
    }
    inFlight = true;
    try {
      await poll();
    } finally {
      inFlight = false;
    }
  }, 5000);
}

export function startTicker(clock) {
  return setInterval(() => clock.tick(), 1000);
}
