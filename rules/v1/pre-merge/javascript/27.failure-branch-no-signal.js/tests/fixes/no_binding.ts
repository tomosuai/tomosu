export async function warm(keys: string[]) {
  for (const key of keys) {
    try {
      await fetch(`https://cache.example.invalid/${key}`, { signal: AbortSignal.timeout(1000) })
    } catch {
      continue
    }
  }
}
