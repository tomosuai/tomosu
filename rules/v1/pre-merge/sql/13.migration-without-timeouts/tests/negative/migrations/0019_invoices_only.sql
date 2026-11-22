CREATE TABLE "invoices" (id bigint PRIMARY KEY, order_id bigint);
ALTER TABLE "invoices" ADD CONSTRAINT "invoices_order_fkey" FOREIGN KEY ("order_id") REFERENCES "orders"("id");
