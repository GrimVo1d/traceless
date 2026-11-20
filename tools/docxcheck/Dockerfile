FROM debian:bookworm-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends libreoffice-writer poppler-utils \
 && rm -rf /var/lib/apt/lists/*
USER nobody
ENV HOME=/tmp
