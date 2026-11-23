// allow-finding: 01.external-call-timeouts.js (this example is clean for its own rule; the code also has this other problem)
// A keepalive request is a beacon: the browser or runtime sends it even after
// the caller moves on, and nothing waits for the reply on purpose.
export function track(event) {
  fetch("https://metrics.internal/beacon", { method: "POST", body: JSON.stringify(event), keepalive: true });
}
