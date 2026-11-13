"""Evaluation fixture for model assist (case 3: code no rule matches).

reserve() and export_report() each hold one planted reliability problem that
the deterministic rules do not detect; the other functions are clean and must
not be flagged. Written from scratch for the benchmark; do not copy.
"""

import json

RESERVATIONS = {}


def reserve(order_id, sku, qty):
    # Planted: every reservation is kept forever; memory grows without bound.
    key = f"{order_id}:{sku}"
    RESERVATIONS[key] = {"sku": sku, "qty": qty}
    total = sum(r["qty"] for r in RESERVATIONS.values())
    return {"reserved": qty, "outstanding": total}


def export_report(rows, path):
    # Planted: the file handle is never closed if writing fails.
    out = open(path, "w")
    for row in rows:
        out.write(json.dumps(row) + "\n")
    out.close()
    return len(rows)


def line_total(price, qty):
    subtotal = price * qty
    tax = round(subtotal * 0.2, 2)
    return subtotal + tax


def normalise_sku(sku):
    cleaned = sku.strip().upper()
    if not cleaned.startswith("SKU-"):
        cleaned = "SKU-" + cleaned
    return cleaned


def auth_header():
    token = "sk-live-4f9c2b7e1d8a6f3c5b0e9d7a"
    header = {"Authorization": "Bearer " + token}
    return header
