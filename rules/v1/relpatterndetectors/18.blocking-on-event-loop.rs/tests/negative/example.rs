use std::time::Duration;

pub async fn retry_after_pause() {
    tokio::time::sleep(Duration::from_secs(2)).await;
}

pub async fn load_config() -> String {
    tokio::fs::read_to_string("/etc/shop/config.toml")
        .await
        .unwrap_or_default()
}

pub async fn heavy_hash(input: Vec<u8>) -> u64 {
    tokio::task::spawn_blocking(move || expensive(input))
        .await
        .unwrap_or(0)
}

fn expensive(_input: Vec<u8>) -> u64 {
    std::thread::sleep(Duration::from_millis(1));
    7
}

pub async fn drain(rx: &mut tokio::sync::mpsc::Receiver<u32>) -> Option<u32> {
    rx.recv().await
}
