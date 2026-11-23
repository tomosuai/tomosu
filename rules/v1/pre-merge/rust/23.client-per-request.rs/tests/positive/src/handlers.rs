use actix_web::{get, HttpResponse};
use reqwest::Client;

#[get("/price")]
async fn price() -> HttpResponse {
    let client = Client::new(); // expect-finding
    let body = client.get("https://pricing.internal/q").send().await;
    let pool = sqlx::PgPool::connect("postgres://orders").await; // expect-finding
    let _ = (body, pool);
    HttpResponse::Ok().finish()
}
