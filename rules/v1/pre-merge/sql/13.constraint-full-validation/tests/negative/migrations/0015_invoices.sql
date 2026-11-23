CREATE TABLE "invoices" (id bigint PRIMARY KEY, customer_id bigint NOT NULL);
ALTER TABLE "invoices" ADD CONSTRAINT "invoices_customer_fkey" FOREIGN KEY ("customer_id") REFERENCES "customers"("id");
