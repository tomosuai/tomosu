from langchain_openai import OpenAIEmbeddings

embedder = OpenAIEmbeddings(timeout=30)


def index_chunks(chunks, batch_size=64):
    vectors = []
    for start in range(0, len(chunks), batch_size):
        batch = chunks[start:start + batch_size]
        vectors.extend(embedder.embed_documents(batch))
    return vectors
