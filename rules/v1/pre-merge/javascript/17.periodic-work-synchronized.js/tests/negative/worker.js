import cron from "node-cron";

cron.schedule("0 * * * *", () => sendDigest());

function sendDigest() {}
