export class Cache {
  refresh(key: string) {
    try {
      this.store.reload(key);
    } catch (e) { /* FIXME: surface this */ }
  }
}
