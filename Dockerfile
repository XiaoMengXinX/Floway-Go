FROM --platform=$BUILDPLATFORM golang:1.27.4-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY tools/webassets ./tools/webassets
COPY web ./web
ENV GOMAXPROCS=1 CGO_ENABLED=0
RUN go run -p=1 -trimpath ./tools/webassets -fetch -out /web-br > /web-digest
ARG TARGETARCH
RUN GOARCH="$TARGETARCH" go build -p=1 -trimpath \
    -ldflags "-X github.com/XiaoMengXinX/Floway-Go/internal/server.webManifestSHA256=$(cat /web-digest)" \
    -o /out/floway ./cmd/floway

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl tzdata \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY --from=build /out/floway /usr/local/bin/
COPY LICENSE NOTICE ./
COPY --from=build /src/web/app/dist/client ./web
COPY --from=build /web-br ./web-br
ENV NODE_ENV=production HOST=0.0.0.0 PORT=8788 \
    FLOWAY_DB_PATH=/data/floway.db FLOWAY_FILES_DIR=/data/files \
    FLOWAY_WEB_DIST_DIR=/app/web FLOWAY_WEB_BROTLI_DIR=/app/web-br
EXPOSE 8788
ENTRYPOINT ["floway"]
