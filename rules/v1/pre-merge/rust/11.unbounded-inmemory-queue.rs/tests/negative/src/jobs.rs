use axum::{http::StatusCode, routing::post, Router};
use tokio::sync::mpsc;

pub fn app() -> Router {
    let (tx, mut rx) = mpsc::channel::<String>(1000);
    let _worker = tokio::spawn(async move {
        while let Some(job) = rx.recv().await {
            let _ = job;
        }
    });
    Router::new().route("/jobs", post(move |body: String| async move {
        match tx.try_send(body) {
            Ok(()) => StatusCode::ACCEPTED,
            Err(_) => StatusCode::SERVICE_UNAVAILABLE,
        }
    }))
}
