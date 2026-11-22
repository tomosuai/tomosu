use actix_web::{get, web, HttpResponse};
use reqwest::Client;

pub struct AppState {
    pub client: Client,
}

pub fn state() -> AppState {
    AppState { client: Client::new() }
}

#[get("/price")]
async fn price(state: web::Data<AppState>) -> HttpResponse {
    let body = state.client.get("https://pricing.internal/q").send().await;
    let _ = body;
    HttpResponse::Ok().finish()
}
