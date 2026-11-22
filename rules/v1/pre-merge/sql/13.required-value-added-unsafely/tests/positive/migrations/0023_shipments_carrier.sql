ALTER TABLE shipments ADD COLUMN "carrierCode" TEXT NOT NULL, -- expect-finding
ALTER COLUMN "trackingRef" DROP NOT NULL;
