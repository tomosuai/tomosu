# allow-finding: 27.retries-no-signal (this example is clean for its own rule; the code also has this other problem)
import openai
from openai import OpenAI
from tenacity import retry, retry_if_exception_type, stop_after_attempt, wait_exponential

client = OpenAI(timeout=30)


@retry(
    retry=retry_if_exception_type((openai.RateLimitError, openai.APITimeoutError)),
    stop=stop_after_attempt(5),
    wait=wait_exponential(multiplier=1, max=30),
)
def summarize(text):
    reply = client.chat.completions.create(model="gpt-4o", messages=[{"role": "user", "content": text}], max_tokens=200)
    return reply.choices[0].message.content
