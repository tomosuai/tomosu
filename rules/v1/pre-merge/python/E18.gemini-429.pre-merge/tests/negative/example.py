import time
from google import genai
from google.genai import errors

client = genai.Client()


def classify(text):
    for attempt in range(5):
        try:
            return client.models.generate_content(model="m", contents=text)
        except errors.ClientError as e:
            time.sleep(retry_after_seconds(e) or 2 ** attempt)
