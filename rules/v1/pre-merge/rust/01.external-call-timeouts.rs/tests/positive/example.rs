use reqwest::Client;

pub async fn quote(sku: &str) -> Result<String, reqwest::Error> {
    reqwest::get(format!("https://pricing.internal/quote/{sku}")) // expect-finding
        .await?
        .text()
        .await
}

pub fn unbounded_client() -> Client {
    Client::new() // expect-finding
}

pub fn unbounded_builder() -> Client {
    Client::builder().user_agent("shop").build().unwrap() // expect-finding
}
