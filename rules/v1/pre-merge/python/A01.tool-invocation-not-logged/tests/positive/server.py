from mcp.server.fastmcp import FastMCP

mcp = FastMCP("billing")


@mcp.tool()
def refund(order_id: str, amount: float) -> str:  # expect-finding
    payments.refund(order_id, amount)
    return "ok"
