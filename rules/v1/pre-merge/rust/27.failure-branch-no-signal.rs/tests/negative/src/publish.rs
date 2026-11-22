pub async fn publish(client: &reqwest::Client, body: String) {
    match client.post("https://events.internal/v1").body(body).send().await {
        Ok(_) => {}
        Err(e) => tracing::warn!("publish failed: {e}"),
    }
}
