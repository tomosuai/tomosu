use axum::Json;

pub async fn avatar() -> Json<String> {
    let mime: mime::Mime = "image/png".parse().unwrap();
    let base = url::Url::parse("https://cdn.example.invalid").expect("static url");
    Json(format!("{} {}", mime, base))
}
