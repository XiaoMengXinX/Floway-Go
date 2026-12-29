.PHONY: build embed web

build: web
	CGO_ENABLED=0 go build -trimpath -o floway ./cmd/floway

embed: web
	CGO_ENABLED=0 go build -trimpath -tags embed_web -o floway ./cmd/floway

web:
	go run ./tools/webassets -fetch
