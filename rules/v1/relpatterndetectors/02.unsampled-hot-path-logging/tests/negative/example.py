import logging

from fastapi import FastAPI

app = FastAPI()
log = logging.getLogger(__name__)
CATALOGUE = [{"sku": "a-1", "name": "lamp"}, {"sku": "b-2", "name": "desk"}]


@app.get("/search")
def search(q: str):
    results = [item for item in CATALOGUE if q in item["name"]]
    log.info("search matched %d of %d items", len(results), len(CATALOGUE))
    return results


def rebuild_index():
    for item in CATALOGUE:
        log.info("indexing %s", item["sku"])
