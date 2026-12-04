# LiteLLM Proxy for the demo, installed from PyPI at a pinned version so the
# demo does not depend on an image tag.
FROM python:3.12-slim
RUN pip install --no-cache-dir "litellm[proxy]==1.112.1"
COPY config.yaml /app/config.yaml
EXPOSE 4000
CMD ["litellm", "--config", "/app/config.yaml", "--host", "0.0.0.0", "--port", "4000"]
