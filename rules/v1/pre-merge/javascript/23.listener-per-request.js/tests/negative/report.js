import express from "express";

const app = express();
process.on("unhandledRejection", (err) => console.error(err));

app.get("/report", (req, res) => {
  const timer = setInterval(() => res.write("."), 1000);
  req.on("close", () => clearInterval(timer));
  res.write("started");
});
