pub fn sessions() -> redis::cluster::ClusterClient {
    redis::cluster::ClusterClient::new(vec!["rediss://sessions.abc123.clustercfg.use1.cache.amazonaws.com:6379"]).unwrap()
}

pub fn local() -> redis::Client {
    redis::Client::open("redis://cache:6379").unwrap()
}
