# newsfeed

A self-hosted, single-user feed reader that publishes **editions** instead of an endless stream.

Sources are collected quietly in the background. At scheduled times (default 08:00 and 16:00) the app freezes a capped edition from what it collected; nothing changes until the next one. Each edition has an end, unread counts, and is kept for a week so a missed one can still be read.

- **Sources:** RSS/Atom/JSON Feed (blogs, Substack, YouTube channels, GitHub releases…), Hacker News (points threshold), Lobsters (score), NASA APOD. Each kind is one adapter in `internal/sources`.
- **Followed vs ranked:** followed sources go in whole (up to a per-source max); ranked sources compete for the remaining slots by score percentile within the source × weight + keyword boosts.
- **Rules:** per-source title include/exclude, global or per-source boost/mute patterns (text or `/regex/`).
- **Dedup:** normalized URLs; a story from several sources shows once with each discussion link.
- **Login:** passkeys (WebAuthn) only, plus one-time recovery codes. No passwords.
- **Admin UI:** sources (with fetch health), rules, schedule, sections, cap, retention, passkeys, sessions, config export/import.
- **Safety:** outbound fetches refuse private, loopback, link-local and CGNAT addresses (also after redirects).

Single static Go binary, SQLite (pure Go, no CGO), server-rendered HTML with a little plain JavaScript.

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `NEWSFEED_ORIGIN` | `http://localhost:8080` | Public URL the browser uses. Passkeys are bound to its host name. |
| `NEWSFEED_ADDR` | `:8080` | Listen address |
| `NEWSFEED_DATA` | `/data` | Directory for `newsfeed.db` |
| `NEWSFEED_SEED` | — | JSON config file imported on first start (only while there are no sources) |
| `NASA_API_KEY` | `DEMO_KEY` | For the APOD source (falls back to the APOD web page) |

Everything else is configured in the admin UI and stored in the database.

## Run

```sh
docker run -d --name newsfeed -p 8080:8080 -v newsfeed-data:/data \
  -e NEWSFEED_ORIGIN=https://newsfeed.example.com ghcr.io/jacksonbarr1/newsfeed:<version>
docker logs newsfeed               # first start prints a one-time passkey enrollment link
docker exec newsfeed /newsfeed admin enroll   # a new link, e.g. after losing all passkeys
```

Put it behind a TLS reverse proxy: passkeys need HTTPS (or `http://localhost`).

## Develop

```sh
go test ./...
NEWSFEED_DATA=./data NEWSFEED_ADDR=127.0.0.1:8080 go run ./cmd/newsfeed
```

Releases: push a tag `vX.Y.Z`; GitHub Actions builds and pushes `ghcr.io/<owner>/newsfeed:X.Y.Z`.
