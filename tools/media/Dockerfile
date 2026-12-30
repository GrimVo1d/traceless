FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ffmpeg libimage-exiftool-perl libheif-examples python3 && rm -rf /var/lib/apt/lists/*
USER nobody
WORKDIR /tmp
ENV HOME=/tmp
