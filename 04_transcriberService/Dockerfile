FROM golang:1.27 AS build
WORKDIR /src

RUN apt-get update && apt-get install -y curl \
 && rm -rf /var/lib/apt/lists/*

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o /out/transcriber ./04_transcriberService/cmd

RUN mkdir -p /model \
 && curl -L -o /model/ggml-tiny.bin \
    https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-tiny.bin

FROM debian:trixie-slim
RUN apt-get update && apt-get install -y libgomp1 ca-certificates \
 && rm -rf /var/lib/apt/lists/*

COPY --from=build /out/transcriber /transcriber
COPY --from=build /model/ggml-tiny.bin /model/ggml-tiny.bin

ENV MODEL_PATH=/model/ggml-tiny.bin

ENTRYPOINT ["/transcriber"]
