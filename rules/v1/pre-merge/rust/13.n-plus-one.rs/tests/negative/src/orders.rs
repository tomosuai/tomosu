use sqlx::PgPool;

pub async fn totals(pool: &PgPool, ids: &[i64]) -> Vec<(i64, i64)> {
    sqlx::query_as("SELECT order_id, count(*) FROM lines WHERE order_id = ANY($1) GROUP BY 1")
        .bind(ids)
        .fetch_all(pool)
        .await
        .unwrap_or_default()
}
