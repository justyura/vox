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

# ubuntu 26.04 carries glibc 2.43, which is what the prebuilt whisper.cpp
# shared library downloaded by bucky links against; debian trixie has 2.41
# and fails with "version `GLIBC_2.43' not found".
FROM ubuntu:26.04
# libgomp1: whisper.cpp threads; libffi8: loaded by jupiterrider/ffi at init
# (kronk/bucky bind whisper.cpp through it); libstdc++6: whisper.cpp itself
RUN apt-get update && apt-get install -y --no-install-recommends \
      libgomp1 libffi8 libstdc++6 ca-certificates \
 && rm -rf /var/lib/apt/lists/*

COPY --from=build /out/transcriber /transcriber
COPY --from=build /model/ggml-tiny.bin /model/ggml-tiny.bin

ENV MODEL_PATH=/model/ggml-tiny.bin

ENTRYPOINT ["/transcriber"]
