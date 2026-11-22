// The incoming request object and a local helper both happen to be called
// `request`; neither is an outbound HTTP client.
export function clientIp(request: Request): string {
  const forwarded = request.headers.get("x-forwarded-for");
  return forwarded ? forwarded.split(",")[0] : "unknown";
}

async function request<T>(path: string, init: RequestInit): Promise<T> {
  const res = await fetch(`https://inventory.internal${path}`, {
    ...init,
    signal: AbortSignal.timeout(5000),
  });
  return (await res.json()) as T;
}

export function stock(sku: string) {
  return request<{ count: number }>(`/stock/${sku}`, { method: "GET" });
}
