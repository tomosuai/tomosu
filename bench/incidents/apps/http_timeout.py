import requests
from fastapi import FastAPI

app = FastAPI()


def charge(amount):
    return requests.post("https://pay.example/charge", json={"amount": amount}).json()


@app.post("/checkout")
def checkout(amount: int):
    return charge(amount)
