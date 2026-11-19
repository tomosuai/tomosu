use reqwest::Client;

pub fn client() -> Client {
    Client::builder()
        .user_agent("shop")
        .build()
        .expect("client config is valid")
}
