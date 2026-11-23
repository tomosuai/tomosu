from langchain.tools import tool


@tool
def refund_order(order_id: str, amount: float) -> str:  # expect-finding
    """Refund an order."""
    return f"refunded {order_id}"
