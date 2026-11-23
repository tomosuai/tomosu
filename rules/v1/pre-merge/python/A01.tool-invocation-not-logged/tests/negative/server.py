import hashlib
import logging

from mcp.server.fastmcp import FastMCP

log = logging.getLogger(__name__)
mcp = FastMCP("billing")


@mcp.tool()
def order_status(order_id: str) -> str:
    args = hashlib.sha256(order_id.encode()).hexdigest()[:12]
    status = orders.status(order_id)
    log.info("tool=order_status args=%s outcome=ok", args)
    return status
