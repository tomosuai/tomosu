import asyncio

from openai import AsyncOpenAI
from openai.types.responses import ResponseFunctionToolCall

client = AsyncOpenAI(timeout=30)


def parse_tool_call(raw: dict):
    call = None
    try:
        call = ResponseFunctionToolCall.model_validate(raw)
    except Exception:
        pass
    return call


async def stream_reply(prompt: str, out: list):
    try:
        stream = await client.chat.completions.create(model="gpt-4o", messages=[{"role": "user", "content": prompt}], stream=True)
        async for chunk in stream:
            out.append(chunk)
    except asyncio.CancelledError:
        pass


async def next_chunk(chunks):
    try:
        return await chunks.__anext__()
    except StopAsyncIteration:
        pass
