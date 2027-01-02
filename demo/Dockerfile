# One image for the demo's Python services (shop, partners, load generator,
# and the LiteLLM demo's support bot).
FROM python:3.12-slim@sha256:df5f432ededef71dda688441d1e57f631b2427541ac6cce5cf65da41745d3f76
WORKDIR /app
# requirements.lock pins every package, transitive ones too, with hashes.
COPY requirements.txt requirements.lock ./
RUN pip install --no-cache-dir --require-hashes -r requirements.lock
COPY shop shop
COPY partners partners
COPY loadgen loadgen
COPY support support
