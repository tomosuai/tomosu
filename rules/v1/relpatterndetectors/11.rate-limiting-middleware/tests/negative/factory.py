from fastapi import FastAPI

from .routes import router


def create_app():
    # The routes live in another module; this file only assembles the app.
    app = FastAPI()
    app.include_router(router)
    return app
