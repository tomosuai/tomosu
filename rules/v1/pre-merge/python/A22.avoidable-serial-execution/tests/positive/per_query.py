from langchain_openai import OpenAIEmbeddings

embedder = OpenAIEmbeddings(timeout=30)


def embed_questions(questions):
    vectors = []
    for question in questions:
        vectors.append(embedder.embed_query(question))  # expect-finding
    return vectors
