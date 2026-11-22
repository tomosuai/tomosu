import express from "express";

const app = express();

app.post("/checkout", async (req, res) => {
  try {
    await charge(req.body);
    res.sendStatus(200);
  } catch (err) {
    console.error("checkout failed", err.message); // expect-finding
    res.sendStatus(500);
  }
});

async function charge(body) {}
