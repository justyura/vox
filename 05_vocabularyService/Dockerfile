FROM golang:1.27 AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download
COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build -o /out/vocab ./05_vocabularyService/cmd

FROM alpine:3.20 AS dict
RUN apk add --no-cache curl \
 && mkdir -p /data \
 && curl -fsSL -o /data/ecdict.csv \
    https://raw.githubusercontent.com/skywind3000/ECDICT/master/ecdict.csv

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/vocab /vocab
COPY --from=dict /data/ecdict.csv /data/ecdict.csv
ENV DICT_PATH=/data/ecdict.csv
EXPOSE 8090

ENTRYPOINT ["/vocab"]
