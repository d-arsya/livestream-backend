# Build locally (podman/docker), never on the VPS. See ../infra-vps/deploy.sh
FROM docker.io/library/golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY *.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /livestream-backend .

FROM scratch
COPY --from=build /livestream-backend /livestream-backend
USER 65534:65534
EXPOSE 8080
ENTRYPOINT ["/livestream-backend"]
