use reqwest::Client;

pub async fn entitlements(c: &Client, user: &str) -> Option<reqwest::Response> {
    c.get(format!("https://entitlements.internal/{user}"))
        .send()
        .await
        .ok()
}
