export function startSync() {
  setInterval(async () => { // expect-finding
    await syncInventory();
  }, 60000);
}

async function syncInventory() {}
