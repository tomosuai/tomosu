pub async fn refresh(cache: Cache) {
    tokio::spawn(async move { // expect-finding
        cache.reload().await?;
        Ok::<(), CacheError>(())
    });
}
