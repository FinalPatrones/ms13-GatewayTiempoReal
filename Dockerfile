# Imagen de producción: binario estático de Go sobre distroless.
# Se compila en la VPS, que tiene poca memoria libre:
# - Las cachés de módulos y de compilación de Go quedan en BuildKit entre
#   despliegues, así que solo se recompila lo que cambió. `docker image prune`
#   no las borra; se liberan con `docker builder prune --filter type=exec.cachemount`.
# - Un paquete a la vez (-p 1), sin backend concurrente (-c=1) y con GOGC=50: la
#   primera compilación tarda más, pero el pico de memoria baja (go-redis solo
#   pedía ~900 MB).
FROM golang:1.25 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOGC=50 go build -p 1 -gcflags=all=-c=1 -trimpath -ldflags="-s -w" -o /servidor ./cmd/servidor

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /servidor /servidor
ENV GIN_MODE=release PUERTO=8080
EXPOSE 8080
ENTRYPOINT ["/servidor"]
