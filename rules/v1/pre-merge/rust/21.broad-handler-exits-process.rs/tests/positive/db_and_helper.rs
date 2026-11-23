pub async fn latest_total(pool: &sqlx::PgPool) -> i64 {
    sqlx::query_scalar("SELECT sum(total) FROM orders; -- nightly rollup")
        .fetch_one(pool)
        .await
        .expect("orders db") // expect-finding
}

pub async fn rates() -> String {
    let resp = reqwest::get("https://fx.internal/rates").await.unwrap(); // expect-finding
    resp.text().await.unwrap_or_default()
}
