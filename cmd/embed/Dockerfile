FROM rust:1-bookworm AS tokenizer
WORKDIR /src
COPY cmd/embed/native/tokenizer ./
RUN cargo build --release

FROM golang:1.25-bookworm AS build
ARG TARGETARCH
ARG REV=1110a243fdf4706b3f48f1d95db1a4f5529b4d41
RUN set -eu; case "$TARGETARCH" in arm64) arch=aarch64;; amd64) arch=x64;; *) exit 1;; esac; \
    curl -fLsS --retry 4 "https://github.com/microsoft/onnxruntime/releases/download/v1.22.1/onnxruntime-linux-${arch}-1.22.1.tgz" -o /tmp/ort.tgz; \
    mkdir /ort; tar xf /tmp/ort.tgz -C /ort --strip-components=1; \
    mkdir /model; for file in tokenizer.json onnx/model.onnx; do curl -fLsS --retry 4 "https://huggingface.co/sentence-transformers/all-MiniLM-L6-v2/resolve/${REV}/${file}" -o "/model/${file##*/}"; done
COPY --from=tokenizer /src/target/release/libcatalog_tokenizer.so /usr/local/lib/
WORKDIR /src
COPY go.mod .
COPY cmd/embed ./cmd/embed
RUN CGO_CFLAGS="-I/ort/include" CGO_LDFLAGS="-L/ort/lib" go build -tags onnx -o /bin/catalog-embed ./cmd/embed

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends curl libgomp1 && rm -rf /var/lib/apt/lists/*
COPY --from=build /ort/lib/libonnxruntime.so* /usr/local/lib/
COPY --from=tokenizer /src/target/release/libcatalog_tokenizer.so /usr/local/lib/
RUN ldconfig
COPY --from=build /model /model
COPY --from=build /bin/catalog-embed /usr/local/bin/
USER 65532:65532
RUN /usr/local/bin/catalog-embed self-test
ENTRYPOINT ["/usr/local/bin/catalog-embed"]
