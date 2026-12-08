# Contributing

Thanks for considering a contribution. This is a small personal-scale project
but PRs and issues are welcome.

## Quick start for a dev environment

```bash
git clone https://github.com/YanivErel-code/jackery-monitor.git
cd jackery-monitor

# Build and run the native Go server
go build -o jackery ./cmd/jackery
(cd ui && npm ci && npm run build)
./jackery serve --http=127.0.0.1:8000 --dir=./pb_data

# Or with Docker:
docker compose up -d --build
```

Open http://localhost:8123 (Docker) or http://localhost:8000 (local binary).

## Running tests

```bash
go test ./...
go vet ./...
```

## Code style

- Go: `gofmt` clean, no ignored errors on persistence paths without a comment.
- UI: SvelteKit in `ui/`; check phone layout (<=600px) for dashboard changes.

## What kinds of changes are welcome

- Bug fixes (especially anything around the reverse-engineered cloud
  protocol — they shift)
- Tests for under-covered modules
- New automation actions beyond Kasa (e.g. Tasmota, Shelly, MQTT-publish)
- New chart features, mobile-layout fixes, accessibility improvements
- Better docs / troubleshooting entries from your own stumbles

## What I'm probably not going to merge

- Multi-tenant / multi-user features — this is a personal monitor
- Anything that introduces a paid third-party dependency

## How to report a security issue

See [SECURITY.md](./SECURITY.md). Don't open a public issue for security bugs.

## How to open a useful issue

- Tell me what you tried and what happened (server log lines help a lot).
- For automation problems, the **Logs tab** in the dashboard is the fastest
  way to see what's happening.
- For Kasa issues, mention the device model — the protocol differs across
  generations.
