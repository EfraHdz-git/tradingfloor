# TradingBud: one binary plus Litestream (SQLite replication to Cloud Storage).
FROM golang:1.27 AS build
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath \
    -ldflags "-s -w -X github.com/EfraHdz-git/tradingbud/internal/httpserver.Version=${VERSION}" \
    -o /out/tradingbud ./cmd/tradingbud

FROM alpine:3.20 AS litestream
ARG LITESTREAM_VERSION=v0.3.13
RUN wget -qO- https://github.com/benbjohnson/litestream/releases/download/${LITESTREAM_VERSION}/litestream-${LITESTREAM_VERSION}-linux-amd64.tar.gz \
    | tar -xz -C /usr/local/bin litestream

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata && adduser -D -u 10001 app && mkdir -p /data && chown app /data
COPY --from=litestream /usr/local/bin/litestream /usr/local/bin/litestream
COPY --from=build /out/tradingbud /app/tradingbud
COPY deploy/litestream.yml /etc/litestream.yml
COPY deploy/entrypoint.sh /app/entrypoint.sh
RUN chmod 0755 /app/entrypoint.sh
USER app
ENV TRADINGBUD_DB=/data/tradingbud.db TRADINGBUD_ENV=cloud
EXPOSE 8080
ENTRYPOINT ["/app/entrypoint.sh"]
