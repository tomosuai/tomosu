import logging

from fastapi import FastAPI

app = FastAPI()
log = logging.getLogger(__name__)
CATALOGUE = [{"sku": "a-1", "name": "lamp"}, {"sku": "b-2", "name": "desk"}]


@app.get("/search")
def search(q: str):
    results = []
    for item in CATALOGUE:
        log.info("checking item %s", item["sku"])  # expect-finding
        if q in item["name"]:
            results.append(item)
    return results
