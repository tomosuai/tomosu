-- allow-finding: 13.migration-without-timeouts (this example is clean for its own rule; the code also has this other problem)
ALTER TABLE orders ADD COLUMN region text NOT NULL DEFAULT 'eu';
ALTER TABLE orders ADD COLUMN note text;
