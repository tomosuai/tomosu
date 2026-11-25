pub fn sessions() -> redis::Client {
    redis::Client::open("rediss://sessions.abc123.clustercfg.use1.cache.amazonaws.com:6379").unwrap() // expect-finding
}
