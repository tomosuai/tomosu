import os

import psycopg
from openai import OpenAI

client = OpenAI(api_key=os.environ["OPENAI_API_KEY"])
conn = psycopg.connect(os.environ["DATABASE_URL"])
local = psycopg.connect("postgresql://app:password@localhost:5432/shop")
