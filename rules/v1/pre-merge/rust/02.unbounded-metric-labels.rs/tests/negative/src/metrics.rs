use prometheus::IntCounterVec;

pub fn record(requests: &IntCounterVec, route: &str, req: &http::Request<()>) {
    requests.with_label_values(&[route, req.method().as_str()]).inc();
}
