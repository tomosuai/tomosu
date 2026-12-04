# One image for the demo's Python services (shop, partners, load generator,
# and the LiteLLM demo's support bot).
FROM python:3.12-slim
WORKDIR /app
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt
COPY shop shop
COPY partners partners
COPY loadgen loadgen
COPY support support
