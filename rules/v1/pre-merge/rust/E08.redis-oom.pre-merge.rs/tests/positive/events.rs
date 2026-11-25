use redis::Commands;

pub fn publish(con: &mut redis::Connection, id: &str) -> redis::RedisResult<String> {
    con.xadd("events", "*", &[("id", id)]) // expect-finding
}
