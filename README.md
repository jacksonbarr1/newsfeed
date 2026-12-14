# newsfeed

A self-hosted, single-user feed reader that publishes **editions** instead of an endless stream.

Sources are collected quietly in the background. At scheduled times (default 08:00 and 16:00) the app freezes a capped edition from what it collected; nothing changes until the next one. Each edition has an end, unread counts, and is kept for a week so a missed one can still be read.

- **Sources:** RSS/Atom/JSON Feed (blogs, Substack, YouTube channels, GitHub releases…), Hacker News (points threshold), Lobsters (score), NASA APOD (science.nasa.gov feed, no key). Each kind is one adapter in `internal/sources`.
- **Followed vs ranked:** followed sources go in whole (up to a per-source max); ranked sources compete for the remaining slots by score percentile within the source × weight + keyword boosts.
- **Rules:** per-source title include/exclude, global or per-source boost/mute patterns (text or `/regex/`).
- **Dedup:** normalized URLs; a story from several sources shows once with each discussion link.
- **Login:** passkeys (WebAuthn) only, plus one-time recovery codes. No passwords.
- **Admin UI:** sources (with fetch health), rules, schedule, sections, cap, retention, passkeys, sessions, config export/import.
- **Edition cap:** followed sources first (newest first), then ranked items by score, each source limited by its own max. With "fill to this number" (default on), slots still free go to the best items cut only by a source max.
- **Section budgets:** each section gets a share of the edition (relative weights); unused slots flow to the others, share 0 means leftovers only, followed posts stay guaranteed. Off until enabled in settings.
- **Stats:** per section and per source over 7/30/90 days: fetched, offered (shown + cut) and shown per day and per edition, cut share, and how many shown items you opened, marked read, or left untouched; a 14-day table and cut reasons per source.
- **Safety:** outbound fetches refuse private, loopback, link-local and CGNAT addresses (also after redirects).

**Documentation:** the [user guide](docs/guide.md) explains how every feature behaves and is meant to; see also the [changelog](CHANGELOG.md). Both are served in the app at `/docs`.

Single static Go binary, SQLite (pure Go, no CGO), server-rendered HTML with a little plain JavaScript.

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `NEWSFEED_ORIGIN` | `http://localhost:8080` | Public URL the browser uses. Passkeys are bound to its host name. |
| `NEWSFEED_ADDR` | `:8080` | Listen address |
| `NEWSFEED_DATA` | `/data` | Directory for `newsfeed.db` |
| `NEWSFEED_SEED` | — | JSON config file imported on first start (only while there are no sources) |

Everything else is configured in the admin UI and stored in the database.

## Run

```sh
docker run -d --name newsfeed -p 8080:8080 -v newsfeed-data:/data \
  -e NEWSFEED_ORIGIN=https://newsfeed.example.com ghcr.io/jacksonbarr1/newsfeed:<version>
docker logs newsfeed               # first start prints a one-time passkey enrollment link
docker exec newsfeed /newsfeed admin enroll   # a new link, e.g. after losing all passkeys
```

Put it behind a TLS reverse proxy: passkeys need HTTPS (or `http://localhost`).

## Dashboard widget

`GET /api/widget` returns counts for a dashboard (e.g. Homepage's `customapi` widget). It returns no titles or links:

```json
{"unread":7,"total":20,"edition":"Sat 08:00","backlog":3,"sources_failing":0}
```

`unread` and `total` describe the latest edition, `backlog` is the unread count across older retained editions, and `sources_failing` counts enabled sources whose last fetch failed. Create the read-only token in **Admin → Security → Dashboard widget** and send it as `Authorization: Bearer <token>`. Only its hash is stored, and replacing or revoking it takes effect immediately.


## Health check for monitors

`GET /api/health` (same token as the widget) returns `200 ok`, or `503` with one line per problem:

```
edition Mon 16:00 was not built (45m overdue)
source Lobsters: Get "https://lobste.rs/hottest.json": context deadline exceeded
```

It reports an edition as missing 15 minutes after its slot. If the slot is older than the late-build window (Admin → Settings) it is never built, and the check stays at 503 until the next slot's edition exists. A failing source clears on its next successful fetch. In Uptime Kuma, a plain HTTP(s) monitor with the `Authorization: Bearer <token>` header is enough: any non-2xx is down, and the alert includes the body if you turn on "Save HTTP Error Response".
## Develop

```sh
go test ./...
NEWSFEED_DATA=./data NEWSFEED_ADDR=127.0.0.1:8080 go run ./cmd/newsfeed
```

Releases: push a tag `vX.Y.Z`; GitHub Actions builds and pushes `ghcr.io/<owner>/newsfeed:X.Y.Z`.
