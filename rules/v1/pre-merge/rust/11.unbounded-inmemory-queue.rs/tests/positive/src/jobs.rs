use axum::{routing::post, Router};
use tokio::sync::mpsc;

pub fn app() -> Router {
    let (tx, mut rx) = mpsc::unbounded_channel(); // expect-finding
    let _worker = tokio::spawn(async move {
        while let Some(job) = rx.recv().await {
            let _: String = job;
        }
    });
    Router::new().route("/jobs", post(move |body: String| async move {
        let _ = tx.send(body);
        "queued"
    }))
}
