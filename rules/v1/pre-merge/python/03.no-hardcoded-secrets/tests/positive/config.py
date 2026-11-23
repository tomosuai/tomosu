import psycopg
from openai import OpenAI

client = OpenAI(api_key="sk-proj-4f9Qx2LmT7vB1nR8sK3dW6yZ0aH5jP2c")  # expect-finding
conn = psycopg.connect("postgresql://app:Tr7!kq92xWz@db.internal:5432/shop")  # expect-finding
