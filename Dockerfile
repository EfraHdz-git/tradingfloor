# Builds either Go binary: docker build --build-arg CMD=api|worker .
FROM golang:1.27 AS build
ARG CMD=api
ARG VERSION=dev
WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath \
    -ldflags "-s -w -X github.com/EfraHdz-git/tradingbud/internal/httpserver.Version=${VERSION}" \
    -o /out/app ./cmd/${CMD}

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/app /app
USER nonroot
EXPOSE 8080
ENTRYPOINT ["/app"]
