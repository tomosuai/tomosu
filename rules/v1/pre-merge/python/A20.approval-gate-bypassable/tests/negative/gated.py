# allow-finding: A01.tool-invocation-not-logged (the tool also runs with nothing recorded)
from agents import function_tool
from mcp.server.fastmcp import FastMCP
from mcp.types import ToolAnnotations

files = FastMCP("files")


@files.tool(annotations=ToolAnnotations(destructiveHint=True))
def delete_file(path: str) -> str:
    """Delete a file; clients pause destructive tools for a person's approval."""
    return f"deleted {path}"


@function_tool(needs_approval=True)
async def charge_card(customer_id: str, cents: int) -> str:
    """Charge a customer's card."""
    return f"charged {customer_id}"
