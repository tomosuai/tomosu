import logging

import grpc
import openai
from fastapi import FastAPI
from kafka import KafkaConsumer
from openai import OpenAI

import quotes_pb2
import quotes_pb2_grpc

app = FastAPI()
log = logging.getLogger(__name__)
channel = grpc.insecure_channel("quotes:50051")
stub = quotes_pb2_grpc.QuotesStub(channel)
client = OpenAI()


@app.get("/quote")
def quote(sku: str):
    return stub.GetQuote(quotes_pb2.QuoteRequest(sku=sku))


@app.post("/summary")
def summary(text: str):
    for attempt in range(5):
        try:
            r = client.chat.completions.create(model="m", messages=[{"role": "user", "content": text}])
            return r.choices[0].message.content
        except openai.RateLimitError:
            continue


def bill_orders():
    orders = KafkaConsumer("orders", bootstrap_servers="kafka:9092", group_id="billing")
    for record in orders:
        charge(record.value)


def charge(value):
    return value


@app.post("/refund")
def refund(order_id: str):
    attempts = 3
    ok = False
    if not ok:
        log.error("refund retries exhausted after %d attempts for order %s", attempts, order_id)
    return {"ok": ok}
