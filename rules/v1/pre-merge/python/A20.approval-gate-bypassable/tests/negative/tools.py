from langchain.tools import tool


@tool
def refund_order(order_id: str, amount: float, confirmation_id: str) -> str:
    """Refund an order once a person has confirmed it."""
    return f"refunded {order_id}"


@tool
def lookup_order(order_id: str) -> str:
    """Look up an order."""
    return order_id
