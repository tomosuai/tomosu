use futures::future::join_all;
use futures::{stream, StreamExt};

pub async fn prices(client: &reqwest::Client, urls: Vec<String>) -> Vec<reqwest::Result<reqwest::Response>> {
    stream::iter(urls)
        .map(|u| client.get(u).send())
        .buffer_unordered(8)
        .collect()
        .await
}

pub async fn both(client: &reqwest::Client) -> Vec<reqwest::Result<reqwest::Response>> {
    join_all(vec![client.get("https://a.internal").send(), client.get("https://b.internal").send()]).await
}
