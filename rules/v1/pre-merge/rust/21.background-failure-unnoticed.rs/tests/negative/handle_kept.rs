use tokio::task::JoinHandle;

pub fn start_indexer() -> JoinHandle<()> {
    tokio::spawn(async move {
        run_indexer().await;
    })
}

pub struct Worker {
    handle: Option<JoinHandle<()>>,
}

impl Worker {
    pub fn start(&mut self) {
        self.handle = Some(tokio::spawn(async move { run_indexer().await }));
    }
}

async fn run_indexer() {}
