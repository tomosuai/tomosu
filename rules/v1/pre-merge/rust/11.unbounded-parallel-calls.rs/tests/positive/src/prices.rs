use futures::future::join_all;

pub async fn prices(client: &reqwest::Client, urls: &[String]) -> Vec<reqwest::Result<reqwest::Response>> {
    join_all(urls.iter().map(|u| client.get(u).send())).await // expect-finding
}
