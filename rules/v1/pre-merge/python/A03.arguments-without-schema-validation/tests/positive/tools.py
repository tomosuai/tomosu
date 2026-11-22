import json

from openai import OpenAI

client = OpenAI(timeout=30)


def run_tool(reply):
    call = reply.choices[0].message.tool_calls[0]
    args = json.loads(call.function.arguments)  # expect-finding
    return lookup_order(args["order_id"])


def lookup_order(order_id):
    return {"id": order_id}
