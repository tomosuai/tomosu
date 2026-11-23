export async function transfer(client, src, dst, amount) {
  await client.query("BEGIN ISOLATION LEVEL SERIALIZABLE"); // expect-finding
  await client.query("UPDATE accounts SET balance = balance - $1 WHERE id = $2", [amount, src]);
  await client.query("UPDATE accounts SET balance = balance + $1 WHERE id = $2", [amount, dst]);
  await client.query("COMMIT");
}

export async function reserve(prisma, item) {
  return prisma.$transaction(async (tx) => tx.stock.update({ where: { item }, data: { n: { decrement: 1 } } }), { // expect-finding
    isolationLevel: Prisma.TransactionIsolationLevel.Serializable,
  });
}
