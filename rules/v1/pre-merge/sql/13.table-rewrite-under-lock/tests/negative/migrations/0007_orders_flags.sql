-- allow-finding: 13.migration-without-timeouts (this example is clean for its own rule; the code also has this other problem)
ALTER TABLE orders ADD COLUMN note text DEFAULT 'none';
ALTER TABLE orders ADD COLUMN archived boolean;
