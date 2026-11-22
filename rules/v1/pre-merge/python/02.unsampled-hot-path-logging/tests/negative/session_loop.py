# allow-finding: 11.rate-limiting-middleware (this example is clean for its own rule; the code also has this other problem)
import logging

from fastapi import FastAPI, WebSocket

app = FastAPI()
logger = logging.getLogger(__name__)


@app.websocket("/ws/{session_id}")
async def session(websocket: WebSocket, session_id: str):
    await websocket.accept()
    # One long-lived session: the loop is the session, not a batch of items.
    while True:
        message = await websocket.receive_json()
        if message["type"] == "image":
            logger.info("Received image message (session %s).", session_id)
        await websocket.send_json({"ok": True})
