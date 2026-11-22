use actix_web::{get, post, web, HttpResponse};

#[get("/items/{id}")]
async fn item(path: web::Path<String>) -> HttpResponse {
    let id: u64 = path.into_inner().parse().unwrap(); // expect-finding
    HttpResponse::Ok().body(id.to_string())
}

#[post("/orders")]
async fn create(body: web::Bytes) -> HttpResponse {
    let order: serde_json::Value = serde_json::from_slice(&body).expect("valid json"); // expect-finding
    HttpResponse::Ok().json(order)
}
