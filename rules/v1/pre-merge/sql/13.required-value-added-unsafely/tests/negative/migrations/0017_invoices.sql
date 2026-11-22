CREATE TABLE "invoices" (id bigint PRIMARY KEY, number text);
ALTER TABLE "invoices" ALTER COLUMN "number" SET NOT NULL;
ALTER TABLE "invoices" ADD COLUMN "total" numeric NOT NULL;
