-- The new column is nullable; NOT NULL is being dropped from another column, not added.
ALTER TABLE shipments ADD COLUMN "carrierCode" TEXT,
ALTER COLUMN "trackingRef" DROP NOT NULL;
