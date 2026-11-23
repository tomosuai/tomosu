use std::fs;

pub fn remove_cache(path: &str) {
    if let Err(_e) = fs::remove_file(path) {
        // The cache may never have been written; a missing file is the goal.
    }
}
