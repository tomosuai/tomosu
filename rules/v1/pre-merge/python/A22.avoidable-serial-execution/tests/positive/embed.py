from openai import OpenAI

client = OpenAI(timeout=30)


def embed_all(documents):
    vectors = []
    for doc in documents:
        reply = client.embeddings.create(model="text-embedding-3-small", input=doc)  # expect-finding
        vectors.append(reply.data[0].embedding)
    return vectors
