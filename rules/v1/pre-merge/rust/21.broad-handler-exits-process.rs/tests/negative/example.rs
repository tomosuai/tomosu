use reqwest::Client;

pub async fn quote(c: &Client, sku: &str) -> Result<String, reqwest::Error> {
    let resp = c
        .get(format!("https://pricing.internal/quote/{sku}"))
        .send()
        .await?;
    resp.text().await
}

pub async fn charge(c: &Client, order: &str) -> Result<u16, reqwest::Error> {
    match c
        .post(format!("https://payments.internal/{order}"))
        .send()
        .await
    {
        Ok(r) => Ok(r.status().as_u16()),
        Err(e) => {
            tracing::warn!(error = %e, "charge failed");
            Err(e)
        }
    }
}

pub fn port_from(raw: &str) -> u16 {
    raw.parse().unwrap_or(8080)
}

pub fn local_unwrap(v: Option<u32>) -> u32 {
    v.unwrap_or(0)
}
