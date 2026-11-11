from google import genai
from google.genai import errors

client = genai.Client()


def classify(text):
    for _ in range(10):  # expect-finding
        try:
            return client.models.generate_content(model="m", contents=text)
        except errors.ClientError:
            continue
