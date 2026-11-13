use sqlx::PgPool;

pub async fn count(pool: &PgPool) -> u64 {
    sqlx::query("SELECT 1").execute(pool).await.unwrap_or_default().rows_affected()
}
