# allow-finding: 11.rate-limiting-middleware (this example is clean for its own rule; the code also has this other problem)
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


@app.get("/debug-search")
def debug_search(q: str):
    results = []
    for item in CATALOGUE:
        log.debug("checking item %s", item["sku"])
        if q in item["name"]:
            results.append(item)
    return results
