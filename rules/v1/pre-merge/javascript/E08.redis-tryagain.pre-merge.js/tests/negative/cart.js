const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

export async function addItem(cluster, cartId, sku) {
  for (let attempt = 0; attempt < 5; attempt++) {
    try {
      await cluster.hincrby(`cart:${cartId}`, sku, 1);
      return;
    } catch (err) {
      if (!String(err.message).startsWith("TRYAGAIN")) throw err;
      await sleep(Math.min(50 * 2 ** attempt, 1000));
    }
  }
  throw new Error("cache busy");
}
