-- MySQL has no NOT VALID; this is the MySQL copy of a multi-database migration.
ALTER TABLE parts ADD FOREIGN KEY (supplier_id) REFERENCES suppliers (id) ON DELETE CASCADE;
