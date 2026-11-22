use std::collections::HashMap;

// A missing header is an Option, not a failed dependency.
pub fn client_name(headers: &HashMap<String, String>) -> String {
    headers.get("x-client").cloned().unwrap_or_default()
}

// The store error is propagated with `?`; only "no row" falls back.
pub async fn quota(db: &Store, user: &str) -> Result<u64, StoreError> {
    Ok(db.get(user).await?.unwrap_or(100))
}

// Telling a worker thread the result; a vanished receiver is not a failure here.
pub fn reply(tx: std::sync::mpsc::Sender<u64>, value: u64) {
    tx.send(value).ok();
}

pub struct Store;
pub struct StoreError;
impl Store {
    pub async fn get(&self, _k: &str) -> Result<Option<u64>, StoreError> {
        Ok(None)
    }
}
