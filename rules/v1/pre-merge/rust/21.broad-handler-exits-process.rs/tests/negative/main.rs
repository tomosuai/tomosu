use sqlx::postgres::PgPoolOptions;

#[tokio::main]
async fn main() {
    // Failing fast at start-up is the point: there is nothing to serve without the database.
    let pool = PgPoolOptions::new()
        .max_connections(5)
        .connect("postgres://app")
        .await
        .expect("can't connect to database");
    let _ = pool;
}
