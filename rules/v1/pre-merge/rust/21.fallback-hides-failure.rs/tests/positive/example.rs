use reqwest::Client;

pub async fn entitlements(c: &Client, user: &str) -> Vec<String> {
    let resp = c
        .get(format!("https://entitlements.internal/{user}"))
        .send()
        .await
        .unwrap_or_default(); // expect-finding
    resp.json().await.unwrap_or_default()
}

pub async fn fraud_ok(c: &Client, order: &str) -> bool {
    c.post(format!("https://fraud.internal/{order}"))
        .send()
        .await
        .ok() // expect-finding
        .is_some()
}
