# Solar Pow Monitor — native Go server with built Svelte UI.

# ---------- Stage 1: build the SvelteKit SPA into web/next ----------
FROM node:22-bookworm-slim AS ui-build
WORKDIR /ui
COPY ui/package.json ui/package-lock.json ./
RUN npm ci
COPY ui/ ./
RUN npm run build

# ---------- Stage 2: build the Go server ----------
FROM golang:1.27-bookworm AS go-build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go models.json ./
COPY cmd ./cmd
COPY internal ./internal
COPY migrations ./migrations
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /jackery ./cmd/jackery

# ---------- Stage 3: runtime ----------
FROM debian:bookworm-slim AS go-runtime
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates tzdata \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY --from=go-build /jackery /app/jackery
# adapter-static currently writes web/next, not ui/build.
COPY --from=ui-build /web/next /app/pb_public
RUN mkdir -p /data
VOLUME ["/data"]
EXPOSE 8000
ENTRYPOINT ["/app/jackery"]
CMD ["serve", "--http=0.0.0.0:8000", "--dir=/data/pb_data"]
