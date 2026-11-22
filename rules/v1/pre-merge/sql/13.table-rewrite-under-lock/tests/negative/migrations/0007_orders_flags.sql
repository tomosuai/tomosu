ALTER TABLE orders ADD COLUMN note text DEFAULT 'none';
ALTER TABLE orders ADD COLUMN archived boolean;
