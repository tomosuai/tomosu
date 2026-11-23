import asyncio


async def export(report):
    return await asyncio.wait_for(asyncio.to_thread(render_pdf, report), timeout=10)  # expect-finding
