FROM golang:1.25-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/catalog-api ./cmd/api

FROM debian:bookworm-slim
COPY --from=build /out/catalog-api /usr/local/bin/catalog-api
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/catalog-api"]
