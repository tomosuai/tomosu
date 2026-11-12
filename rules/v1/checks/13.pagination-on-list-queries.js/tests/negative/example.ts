import { PrismaClient } from "@prisma/client";

const db = new PrismaClient();

export async function GET(req: Request) {
  const cursor = new URL(req.url).searchParams.get("cursor") ?? undefined;
  const orders = await db.order.findMany({
    where: { status: "open" },
    take: 50,
    skip: cursor ? 1 : 0,
  });
  return Response.json(orders);
}

export async function one(id: string) {
  return db.order.findUnique({ where: { id } });
}
