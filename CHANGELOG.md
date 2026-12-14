# Changelog

All notable changes. Versions follow [semantic versioning](https://semver.org/): before 1.0, a new feature raises the minor number and a fix the patch number. Each version is a git tag and a container image `ghcr.io/jacksonbarr1/newsfeed:<version>`.

## 0.6.3 (2026-12-13)

- **Fewer false alarms:** `/api/health` and the widget's `sources_failing` count a source only after 12 hours without a successful fetch. The sources list still shows every error immediately, with its retry button.

## 0.6.2 (2026-12-13)

- **Retry button** next to a failed source (sources list and the source's page): fetches it right away and reports whether it works again, instead of waiting for its next interval.
- **Plain-language fetch errors** in the admin UI and `/api/health` (e.g. "The site took too long to respond."); the technical error stays in the log.
- **Fix:** on `/docs` the changelog overlapped the table of contents.

## 0.6.1 (2026-12-13)

- **Fix:** the note under the sections table showed the saved edition size; it now follows the *items per edition* box as you type, like the slots column.

## 0.6.0 (2026-12-13)

- **Section budgets.** Each section has a share; with *balance editions by section share* on, editions are split between sections in proportion to their shares. Unused slots flow to the other sections, share 0 means "only leftovers", followed posts stay guaranteed, and fill to cap becomes the last, balanced step. Off by default: editions are built exactly as before until you turn it on. See [section balancing](#balance).
- **Sections table in settings:** order, name and share per section, with a live "slots" preview. Renaming a section now keeps its sources (before, a rename was a delete plus an add).
- **Stats by section:** target vs average shown per edition, and how often each section was starved.
- **Built-in docs** at `/docs`: this changelog and a user guide covering every feature.
- Config export/import carries section shares and the balancing switch; older files keep the current values.
- Database: migration `003` adds `sections.share` (default 1).

## 0.5.0 (2026-12-13)

- **Fill to cap** (setting, on by default): free slots left by sources' own maxes go to the best items cut only by a source max.
- **Stats:** Admin → Stats (all sources over 7/30/90 days, sortable) and a page per source (windows side by side, cut/fill reasons, last 14 days).

## 0.4.0 (2026-12-13)

- **`GET /api/health`** for monitors: `200 ok`, or `503` listing an overdue edition and failing sources. Uses the widget token.

## 0.3.0 (2026-12-13)

- **Item menu (⋯)** replaces the × button: *Mark read* / *Mark unread*. Keys: `x` toggles read, `m` opens the menu.
- Routes `/items/{id}/read` and `/items/{id}/unread` replace `/dismiss` and `/restore`.

## 0.2.0 (2026-12-13)

- **Dashboard widget:** `GET /api/widget` (unread, total, edition, backlog, failing sources) with a read-only bearer token managed in Admin → Security.

## 0.1.3 (2026-12-13)

- **Fix:** form posts (e.g. saving settings) were refused with 403 when the browser sent `Origin: null`. The origin check now falls back to `Sec-Fetch-Site: same-origin`; the referrer policy is `same-origin`.

## 0.1.2 (2026-12-13)

- **NASA APOD** now reads NASA's science.nasa.gov feed; the old api.nasa.gov API was archived on 2026-12-01. No API key needed.

## 0.1.1 (2026-12-13)

- Dependency and CI action updates; no app changes.

## 0.1.0 (2026-12-13)

First release.

- Scheduled, frozen, capped editions with retention, unread counts and late builds after downtime.
- Sources: RSS/Atom, Hacker News (points threshold), Lobsters (hottest or a tag), NASA APOD. Followed and ranked modes, weight, per-source max, min score, max age, title filters, boost and mute rules, duplicate detection by canonical URL.
- Reading UI: sections or list layout, thumbnails, keyboard navigation, why line, mark all read; installable as a PWA.
- Passkey sign-in with enrollment links, recovery codes, sessions and throttling.
- Admin UI for sources, rules, settings and security; config export/import and a one-time seed file.
- Hardened fetching (public IPs only), strict security headers, distroless container running as non-root.
