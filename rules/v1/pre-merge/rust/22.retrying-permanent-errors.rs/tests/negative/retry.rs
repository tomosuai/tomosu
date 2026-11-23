use std::time::Duration;

async fn fetch(client: &reqwest::Client, url: &str) -> Option<String> {
    for attempt in 0..5 {
        if let Ok(resp) = client.get(url).send().await {
            if resp.status().is_success() {
                return resp.text().await.ok();
            }
            if resp.status().is_client_error() {
                return None;
            }
        }
        tokio::time::sleep(Duration::from_secs(attempt)).await;
    }
    None
}
