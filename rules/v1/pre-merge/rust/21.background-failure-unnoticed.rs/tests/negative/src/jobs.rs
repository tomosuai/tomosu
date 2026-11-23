pub async fn after_checkout(order: String) {
    let handle = tokio::spawn(async move { send_receipt(&order).await });
    if let Ok(Err(e)) = handle.await {
        tracing::error!("receipt failed: {e}");
    }
}

async fn send_receipt(_order: &str) -> Result<(), String> {
    Ok(())
}
