# A module-level message list that every request appends to.
from flask import Flask, request
from openai import OpenAI

app = Flask(__name__)
client = OpenAI(timeout=30)
history = []


@app.route("/ask", methods=["POST"])
def ask():
    history.append({"role": "user", "content": request.json["q"]})
    resp = client.chat.completions.create(model="gpt-4o-mini", messages=history)  # expect-finding
    history.append({"role": "assistant", "content": resp.choices[0].message.content})
    return resp.choices[0].message.content
