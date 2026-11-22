-- allow-finding: 13.migration-without-timeouts (this example is clean for its own rule; the code also has this other problem)
-- The new column is nullable; NOT NULL is being dropped from another column, not added.
ALTER TABLE shipments ADD COLUMN "carrierCode" TEXT,
ALTER COLUMN "trackingRef" DROP NOT NULL;
