use reqwest::Client;
use std::time::Duration;

pub fn bounded_client() -> Client {
    Client::builder()
        .timeout(Duration::from_secs(10))
        .build()
        .unwrap()
}

pub async fn quote(c: &Client, sku: &str) -> Result<String, reqwest::Error> {
    c.get(format!("https://pricing.internal/quote/{sku}"))
        .send()
        .await?
        .text()
        .await
}

pub fn not_a_request(cache: &std::collections::HashMap<String, String>) -> Option<&String> {
    cache.get("quote")
}
