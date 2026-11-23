use tracing::error;

pub async fn start(link: Link, mut jobs: Jobs) {
    tokio::spawn(async move {
        if let Err(e) = link.drive().await {
            error!("link driver stopped: {e}");
        }
    });

    tokio::spawn(async move {
        while let Some(job) = jobs.next().await {
            match job.run().await {
                Ok(()) => {}
                Err(err) => eprintln!("job {} failed: {err}", job.id),
            }
        }
    });

    tokio::spawn(async move {
        tokio::signal::ctrl_c().await.ok();
        std::process::exit(130);
    });
}

pub fn drive(conn: Conn, done_tx: tokio::sync::oneshot::Sender<Result<(), ConnError>>) {
    tokio::spawn(async move {
        let outcome = conn.finish().await;
        let _ = done_tx.send(outcome);
    });
}
