from fastapi import FastAPI
from sqlalchemy import create_engine
from sqlalchemy.pool import NullPool

app = FastAPI()

engine = create_engine("postgresql+psycopg://app@db/shop", pool_size=10, max_overflow=-1)  # expect-finding
reports = create_engine("postgresql+psycopg://app@db/shop", poolclass=NullPool)  # expect-finding


@app.get("/health")
def health():
    return {"ok": True}
