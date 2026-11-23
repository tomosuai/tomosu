# allow-finding: 11.rate-limiting-middleware (this example is clean for its own rule; the code also has this other problem)
import asyncio

from fastapi import FastAPI, HTTPException

app = FastAPI()
jobs = asyncio.Queue(maxsize=1000)


@app.post("/jobs")
async def submit(job: dict):
    try:
        jobs.put_nowait(job)
    except asyncio.QueueFull:
        raise HTTPException(status_code=503, detail="busy")
    return {"queued": jobs.qsize()}
