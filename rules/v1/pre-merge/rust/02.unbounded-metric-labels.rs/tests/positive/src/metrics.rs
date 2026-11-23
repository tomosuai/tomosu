use prometheus::IntCounterVec;

pub fn record(requests: &IntCounterVec, req: &http::Request<()>) {
    requests.with_label_values(&[req.uri().path(), req.method().as_str()]).inc(); // expect-finding
}
