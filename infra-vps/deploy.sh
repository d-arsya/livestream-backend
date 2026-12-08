#!/usr/bin/env bash
# Build image backend di LOKAL (podman/docker), kirim ke VPS lewat ssh, lalu jalankan compose.
# VPS tidak pernah build image.
# Pemakaian: ./deploy.sh [ssh-host]   (default: roja)
set -euo pipefail

HOST=${1:-roja}
DIR=/media/livestream
cd "$(dirname "$0")"

ssh "$HOST" "test -f $DIR/.env" || {
  echo "Belum ada $DIR/.env di $HOST. Buat dari .env.example dulu (chmod 600)." >&2
  exit 1
}

ENGINE=$(command -v podman || command -v docker)
TAG=$(git rev-parse --short HEAD 2>/dev/null || date +%Y%m%d%H%M%S)
IMAGE=localhost/livestream-backend:$TAG

"$ENGINE" build --platform linux/amd64 -t "$IMAGE" ../backend-go
"$ENGINE" save "$IMAGE" | gzip | ssh "$HOST" 'gunzip | docker load'

scp docker-compose.yml mediamtx.yml "$HOST:$DIR/"
ssh "$HOST" "cd $DIR && \
  if grep -q '^BACKEND_TAG=' .env; then sed -i 's/^BACKEND_TAG=.*/BACKEND_TAG=$TAG/' .env; else echo 'BACKEND_TAG=$TAG' >> .env; fi && \
  docker compose up -d && docker compose ps"
