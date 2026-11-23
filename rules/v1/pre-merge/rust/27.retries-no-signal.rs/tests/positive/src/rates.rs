use backon::{ExponentialBuilder, Retryable};

pub async fn rates(client: &reqwest::Client, url: &str) -> reqwest::Result<String> {
    let fetch = || async { client.get(url).send().await?.text().await };
    fetch.retry(ExponentialBuilder::default()).await // expect-finding
}
