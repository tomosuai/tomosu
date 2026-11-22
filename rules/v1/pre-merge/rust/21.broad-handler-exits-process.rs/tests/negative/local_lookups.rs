use std::collections::HashMap;
use tokio::sync::mpsc;

// Looking up a value the code itself inserted: an invariant, not a dependency.
pub fn price_of(prices: &HashMap<String, u64>, sku: &str) -> u64 {
    *prices.get(sku).expect("sku registered at startup")
}

// An in-process channel whose receiver lives as long as the service.
pub async fn enqueue(tx: &mpsc::Sender<String>, job: String) {
    tx.send(job).await.unwrap();
}

// The expect guards the listener setup; the remote-sounding call comes after.
pub async fn wait_for_stop() {
    let mut stop = tokio::signal::unix::signal(tokio::signal::unix::SignalKind::terminate())
        .expect("signal handler")
        .recv()
        .await;
    let _ = stop.take();
}
