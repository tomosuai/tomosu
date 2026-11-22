import json

from openai import OpenAI

client = OpenAI(timeout=30)


def run_tool(reply):
    call = reply.choices[0].message.tool_calls[0]
    try:
        args = json.loads(call.function.arguments)
    except json.JSONDecodeError as err:
        return {"error": str(err)}
    return lookup_order(args.get("order_id"))


def lookup_order(order_id):
    return {"id": order_id}
