from fastapi import FastAPI, Request
from slowapi import Limiter
from slowapi.util import get_remote_address

limiter = Limiter(key_func=get_remote_address)
app = FastAPI()
app.state.limiter = limiter


@app.get("/search")
@limiter.limit("20/minute")
def search(request: Request, q: str):
    return {"q": q}
