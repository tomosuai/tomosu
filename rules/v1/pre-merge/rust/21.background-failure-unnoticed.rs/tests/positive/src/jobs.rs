pub async fn after_checkout(order: String) {
    tokio::spawn(async move { // expect-finding
        send_receipt(&order).await
    });
}

async fn send_receipt(_order: &str) -> Result<(), String> {
    Ok(())
}
