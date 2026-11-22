pub fn save(path: &str, body: &[u8]) {
    match std::fs::write(path, body) {
        Ok(()) => {}
        Err(_) => { // expect-finding
            // TODO: handle disk full
        }
    }
}
