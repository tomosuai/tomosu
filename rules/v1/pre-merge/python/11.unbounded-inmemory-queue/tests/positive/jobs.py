import asyncio

from fastapi import FastAPI

app = FastAPI()
jobs = asyncio.Queue()  # expect-finding


@app.post("/jobs")
async def submit(job: dict):
    await jobs.put(job)
    return {"queued": jobs.qsize()}
