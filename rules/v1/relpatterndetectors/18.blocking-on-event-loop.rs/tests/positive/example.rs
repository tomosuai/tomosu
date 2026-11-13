use std::time::Duration;

pub async fn retry_after_pause() {
    std::thread::sleep(Duration::from_secs(2)); // expect-finding
}

pub async fn load_config() -> String {
    std::fs::read_to_string("/etc/shop/config.toml").unwrap_or_default() // expect-finding
}

pub async fn drain(rx: &mut tokio::sync::mpsc::Receiver<u32>) -> Option<u32> {
    rx.blocking_recv() // expect-finding
}
