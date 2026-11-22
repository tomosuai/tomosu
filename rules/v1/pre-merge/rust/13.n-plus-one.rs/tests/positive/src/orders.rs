use sqlx::PgPool;

pub async fn totals(pool: &PgPool, ids: &[i64]) -> Vec<i64> {
    let mut out = Vec::new();
    for id in ids {
        let n: i64 = sqlx::query_scalar("SELECT count(*) FROM lines WHERE order_id = $1")
            .bind(id)
            .fetch_one(pool) // expect-finding
            .await
            .unwrap_or(0);
        out.push(n);
    }
    out
}
