use redis::AsyncCommands;

pub async fn prices(con: &mut redis::aio::MultiplexedConnection, keys: &[String]) -> redis::RedisResult<Vec<Option<String>>> {
    con.mget(keys).await
}

pub async fn warm(con: &mut redis::aio::MultiplexedConnection, keys: &[String]) -> redis::RedisResult<()> {
    let mut pipe = redis::pipe();
    for k in keys {
        pipe.get(k);
    }
    pipe.query_async(con).await
}
