from functools import cache, lru_cache

from fastapi import FastAPI

app = FastAPI()


@cache
def user_permissions(user_id):  # expect-finding
    return load(user_id)


@lru_cache(maxsize=None)
def render(template, context_key):  # expect-finding
    return compile_template(template, context_key)


@app.get("/users/{user_id}")
def show(user_id: str, key: str):
    return {"perms": user_permissions(user_id), "page": render("user.html", key)}
