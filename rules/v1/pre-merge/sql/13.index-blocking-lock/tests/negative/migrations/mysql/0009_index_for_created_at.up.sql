-- MySQL (InnoDB) builds secondary indexes online, without blocking writes.
CREATE INDEX idx_created_at ON bookmark (created_at);
