import client from "prom-client";

const requests = new client.Counter({ name: "http_requests_total", help: "Requests", labelNames: ["path", "status"] });

export function record(req, res) {
  requests.inc({ path: req.originalUrl, status: res.statusCode }); // expect-finding
}
