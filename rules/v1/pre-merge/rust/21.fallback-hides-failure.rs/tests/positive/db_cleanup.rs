pub struct Session;

impl Session {
    pub async fn delete(&self, _db: &sqlx::PgPool) -> Result<(), sqlx::Error> {
        Ok(())
    }
}

// A purge job whose deletes can fail silently: rows pile up and nobody knows.
pub async fn purge_expired(db: &sqlx::PgPool, expired: Vec<Session>) {
    for s in expired {
        s.delete(db).await.ok(); // expect-finding
    }
}
