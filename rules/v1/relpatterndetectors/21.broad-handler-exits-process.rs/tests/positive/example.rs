use reqwest::Client;

pub async fn quote(c: &Client, sku: &str) -> String {
    let resp = c
        .get(format!("https://pricing.internal/quote/{sku}"))
        .send()
        .await
        .unwrap(); // expect-finding
    resp.text().await.unwrap_or_default()
}

pub async fn charge(c: &Client, order: &str) -> u16 {
    c.post(format!("https://payments.internal/{order}"))
        .send()
        .await
        .expect("payments must be up") // expect-finding
        .status()
        .as_u16()
}
