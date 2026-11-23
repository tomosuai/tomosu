import client from "prom-client";

const requests = new client.Counter({ name: "http_requests_total", help: "Requests", labelNames: ["route", "status"] });

export function record(req, res) {
  requests.inc({ route: req.route?.path ?? "unmatched", status: res.statusCode });
}
