# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: AGPL-3.0-only
# Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

import grpc
from fastapi import FastAPI

import quotes_pb2
import quotes_pb2_grpc

app = FastAPI()
stub = quotes_pb2_grpc.QuotesStub(grpc.insecure_channel("quotes:50051"))


def get_quote(sku):
    return stub.GetQuote(quotes_pb2.QuoteRequest(sku=sku))


@app.get("/quote")
def quote(sku: str):
    return get_quote(sku)
