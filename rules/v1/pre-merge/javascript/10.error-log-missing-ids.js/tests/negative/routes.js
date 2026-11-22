import express from "express";

const app = express();

app.post("/checkout", async (req, res) => {
  try {
    await charge(req.body);
    res.sendStatus(200);
  } catch (err) {
    console.error("checkout failed", { orderId: req.body.orderId, requestId: req.get("x-request-id"), err: err.message });
    res.sendStatus(500);
  }
});

async function charge(body) {}
