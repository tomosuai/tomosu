pub fn save(path: &str, body: &[u8]) -> std::io::Result<()> {
    match std::fs::write(path, body) {
        Ok(()) => Ok(()),
        Err(e) => {
            // TODO: retry once the disk is cleaned up
            return Err(e);
        }
    }
}
