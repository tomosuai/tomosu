use redis::streams::StreamMaxlen;
use redis::Commands;

pub fn publish(con: &mut redis::Connection, id: &str) -> redis::RedisResult<String> {
    con.xadd_maxlen("events", StreamMaxlen::Approx(100_000), "*", &[("id", id)])
}
