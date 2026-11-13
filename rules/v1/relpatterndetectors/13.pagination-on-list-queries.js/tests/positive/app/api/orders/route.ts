import { PrismaClient } from "@prisma/client";

const db = new PrismaClient();

export async function GET() {
  const orders = await db.order.findMany({ where: { status: "open" } }); // expect-finding
  return Response.json(orders);
}
