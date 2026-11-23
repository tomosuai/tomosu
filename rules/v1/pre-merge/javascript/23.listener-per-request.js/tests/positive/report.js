import express from "express";

const app = express();

app.get("/report", (req, res) => {
  process.on("unhandledRejection", (err) => console.error(req.path, err)); // expect-finding
  setInterval(() => res.write("."), 1000); // expect-finding
  res.write("started");
});
