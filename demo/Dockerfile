# One image for the demo's Python services (shop, partners, load generator,
# and the LiteLLM demo's support bot).
FROM python:3.12-slim@sha256:d348349087e79cfc52b4a3eda389c62ff9cee8f71f01cafb9e0f4e3e7eb70c14
WORKDIR /app
# requirements.lock pins every package, transitive ones too, with hashes.
COPY requirements.txt requirements.lock ./
RUN pip install --no-cache-dir --require-hashes -r requirements.lock
COPY shop shop
COPY partners partners
COPY loadgen loadgen
COPY support support
