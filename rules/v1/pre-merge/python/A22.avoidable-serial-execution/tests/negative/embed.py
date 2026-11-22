from openai import OpenAI

client = OpenAI(timeout=30)


def embed_all(documents):
    reply = client.embeddings.create(model="text-embedding-3-small", input=documents)
    return [item.embedding for item in reply.data]
