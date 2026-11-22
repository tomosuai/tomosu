use actix_web::{get, web, HttpResponse};

#[get("/items/{id}")]
async fn item(path: web::Path<String>) -> HttpResponse {
    match path.into_inner().parse::<u64>() {
        Ok(id) => HttpResponse::Ok().body(id.to_string()),
        Err(_) => HttpResponse::BadRequest().finish(),
    }
}

pub fn default_port() -> u16 {
    "8080".parse().unwrap()
}
