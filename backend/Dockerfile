# Exorails backend — single image containing api, gateway, worker, relay,
# browserd, and migrate plus the cross-compiled Exorails Connect binaries
# served by the API installer.
# Context = backend/ (compose adds ../deploy/connect as the `connect` context
# for the installer files). Static binaries on Alpine, non-root.

FROM golang:1.27-alpine AS build
WORKDIR /src
RUN apk add --no-cache git
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG GIT_SHA=dev
ENV CGO_ENABLED=0 GOFLAGS=-trimpath
RUN go build -ldflags="-s -w" -o /out/api ./cmd/api \
 && go build -ldflags="-s -w" -o /out/gateway ./cmd/gateway \
 && go build -ldflags="-s -w" -o /out/worker ./cmd/worker \
 && go build -ldflags="-s -w" -o /out/migrate ./cmd/migrate \
 && go build -ldflags="-s -w" -o /out/relay ./cmd/relay \
 && go build -ldflags="-s -w" -o /out/browserd ./cmd/browserd

# Exorails Connect agent cross-compiled for Linux amd64/arm64; the API serves
# /app/dist to the installer alongside SHA-256 checksums.
ARG CONNECT_VERSION=dev
RUN mkdir -p /out/dist \
 && GOOS=linux GOARCH=amd64 go build -buildvcs=false -ldflags="-s -w -X main.version=$CONNECT_VERSION" -o /out/dist/exorails-connect-linux-amd64 ./cmd/connect \
 && GOOS=linux GOARCH=arm64 go build -buildvcs=false -ldflags="-s -w -X main.version=$CONNECT_VERSION" -o /out/dist/exorails-connect-linux-arm64 ./cmd/connect \
 && cd /out/dist && for f in exorails-connect-linux-*; do case "$f" in *.sha256) ;; *) sha256sum "$f" > "$f.sha256" ;; esac; done
COPY --from=connect install.sh exorails-connect.service exorails-connect-update.service exorails-connect-update.timer /out/dist/

FROM alpine:3.21 AS runtime
RUN apk add --no-cache ca-certificates tzdata wget && adduser -D -u 10001 app
COPY --from=build /out/ /app/
ARG GIT_SHA=dev
ENV GIT_SHA=$GIT_SHA APP_ENV=production
USER app
WORKDIR /app
# CMD (not ENTRYPOINT) so compose `command:` selects the binary.
CMD ["/app/api"]
