from fastapi import FastAPI

app = FastAPI()  # expect-finding


@app.get("/search")
def search(q: str):
    return {"q": q}
