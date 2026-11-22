import express from "express";
import cron from "node-cron";

const app = express();

cron.schedule("0 * * * *", () => sendDigest()); // expect-finding

app.get("/health", (req, res) => res.send("ok"));
app.listen(3000);

function sendDigest() {}
