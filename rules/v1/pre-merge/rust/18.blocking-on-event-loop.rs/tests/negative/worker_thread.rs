use tokio::sync::mpsc;

// The blocking send runs on a dedicated OS thread started from the async
// function, not on a runtime worker.
pub async fn start_writer(tx: mpsc::Sender<Vec<u8>>) -> std::io::Result<()> {
    std::thread::Builder::new()
        .name("journal-writer".into())
        .spawn(move || {
            let batch = vec![1u8, 2, 3];
            let _ = tx.blocking_send(batch);
        })?;
    Ok(())
}
