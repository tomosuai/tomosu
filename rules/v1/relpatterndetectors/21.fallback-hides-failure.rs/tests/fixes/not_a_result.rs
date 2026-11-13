use reqwest::Client;

pub async fn first_tag(c: &Client) -> String {
    c.get("https://tags.internal/").send().await.map(|r| r.status().to_string()).unwrap_or_default()
}
