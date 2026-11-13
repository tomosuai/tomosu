use reqwest::Client;

pub async fn entitlements(c: &Client, user: &str) -> Result<Vec<String>, reqwest::Error> {
    let resp = c
        .get(format!("https://entitlements.internal/{user}"))
        .send()
        .await?;
    resp.json().await
}

pub async fn fraud_score(c: &Client, order: &str) -> u32 {
    c.post(format!("https://fraud.internal/{order}"))
        .send()
        .await
        .inspect_err(|e| tracing::warn!(error = %e, "fraud score unavailable"))
        .map(|_r| 0)
        .unwrap_or(0)
}

pub fn parse_port(raw: &str) -> u16 {
    raw.parse().unwrap_or(8080)
}
