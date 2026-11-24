export async function addItem(cluster, cartId, sku) {
  for (;;) { // expect-finding
    try {
      await cluster.hincrby(`cart:${cartId}`, sku, 1);
      return;
    } catch (err) {
      if (String(err.message).startsWith("TRYAGAIN")) continue;
      throw err;
    }
  }
}
