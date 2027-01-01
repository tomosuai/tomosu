# One image for the demo's Python services (shop, partners, load generator,
# and the LiteLLM demo's support bot).
FROM python:3.15-slim@sha256:0f67aa500f18586fe4e9bb124c4431661e28e5254fddab76027fc8b8fc751b8a
WORKDIR /app
# requirements.lock pins every package, transitive ones too, with hashes.
COPY requirements.txt requirements.lock ./
RUN pip install --no-cache-dir --require-hashes -r requirements.lock
COPY shop shop
COPY partners partners
COPY loadgen loadgen
COPY support support
