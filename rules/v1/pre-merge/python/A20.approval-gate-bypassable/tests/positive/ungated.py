from agents import function_tool
from mcp.server.fastmcp import FastMCP
from mcp.types import ToolAnnotations

files = FastMCP("files")


@files.tool(annotations=ToolAnnotations(readOnlyHint=False))
def purge_bucket(bucket: str) -> str:  # expect-finding
    """Remove every object in a bucket."""
    return bucket


@function_tool(needs_approval=False)
async def transfer_funds(source: str, target: str, cents: int) -> str:  # expect-finding
    """Move money between accounts."""
    return "ok"
