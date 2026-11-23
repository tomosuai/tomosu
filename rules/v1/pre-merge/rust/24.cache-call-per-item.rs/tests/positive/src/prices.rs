use redis::AsyncCommands;

pub async fn prices(con: &mut redis::aio::MultiplexedConnection, skus: &[String]) -> Vec<Option<String>> {
    let mut out = Vec::new();
    for sku in skus {
        let v: Option<String> = con.get(format!("price:{sku}")).await.unwrap_or(None); // expect-finding
        out.push(v);
    }
    out
}
