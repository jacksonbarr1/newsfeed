# newsfeed user guide

newsfeed is a calm, self-hosted reading list. Sources are collected quietly in the background; at fixed times the app freezes an **edition**: a short, capped list that does not change until the next one. When you reach the end, you are done.

This guide describes how every feature behaves and why. It is built into the app at `/docs` and lives in the repository as `docs/guide.md`; the [changelog](#changelog) is below it.

## Contents at a glance {#overview}

| Area | Where | What it does |
|---|---|---|
| Edition | `/` | The latest edition: items grouped by section, unread count, item menu |
| Editions | `/editions` | Every retained edition with its unread count |
| Sources | Admin → sources | What is collected, how often, and how each source competes |
| Rules | Admin → rules | Boost or mute posts by keyword |
| Stats | Admin → stats | Throughput, open rates and section balance |
| Settings | Admin → settings | Schedule, edition size, sections and their shares, retention |
| Security | Admin → security | Passkeys, recovery codes, sessions, widget token |
| API | `/api/widget`, `/api/health`, `/healthz` | Dashboard counts and monitoring |

## Editions and the schedule {#editions}

- **Edition times** are set in Admin → Settings, one per line: `08:00` (every day) or `10:00 sat,sun` (only those days). Times use the configured time zone (an IANA name such as `America/New_York`). The settings page lists the next few upcoming editions.
- **How an edition is built:** every 30 seconds the scheduler works out the most recent edition time. If no edition exists for it yet, it builds one immediately. Each time has a unique key, so an edition can never be built twice.
- **After a restart** the scheduler first waits for the first collection pass (at most 5 minutes) so the edition is not built from an empty pool.
- **Missed editions** (the app was down at the edition time) are built late if they are at most *late build window* hours old (default 6, range 0–24). Older ones are skipped on purpose: a stale edition is worse than none. The next edition time is then built normally.
- **Each edition is frozen.** Items collected later wait for the next edition. Every item placed in an edition, shown or cut, is used up and never offered again (no carry-over).
- **Retention:** editions are kept *keep editions* days (default 7) so a missed one can still be read.

## Reading {#reading}

- The home page shows the **latest edition**. The status line shows how many items are unread, the total, and how many were cut. If older retained editions still have unread items, a *missed* line links to them.
- **Opening** an item's title (or its discussion link) marks it read. Read items fade.
- **The ⋯ menu** on each item offers *Mark read* (for an unread item: marks it read without opening; the stats count it as "marked read") or *Mark unread* (for a read item: clears both opened and marked read; the stats still remember that you once opened it). The menu works without JavaScript too.
- **Mark all read** at the end of an edition marks every unread shown item as read without opening.
- **why:** each item has a small *why* line (visible on hover or when selected) explaining its score and which limit placed it, e.g. `score 412 = p93 within Hacker News; weight 1; section Tech #2`.
- **Thumbnails** are loaded directly from the source site, without sending a referrer.
- **Summaries:** when a feed provides a description, up to two lines of it are shown under the title.
- **Duplicates:** when two sources link the same article (same canonical URL, first seen within 7 days), it appears once; the second source's discussion link is added next to the first.

### Keyboard {#keys}

| Key | Action |
|---|---|
| `j` / `k` | Next / previous item |
| `o` or `Enter` | Open the selected item |
| `c` | Open its discussion (comments) |
| `x` | Toggle read / unread |
| `m` | Open the item menu |
| `Esc` | Close menus |

## Sources {#sources}

Each source is fetched on its own interval (*fetch every*, 10–1440 minutes); the collector checks every minute which sources are due. Saving a source fetches it again within a minute.

| Type | What it fetches | Score |
|---|---|---|
| RSS / Atom | Any feed URL | none (ranked by recency) |
| Hacker News | Stories with at least *min score* points | points |
| Lobsters | The hottest list, or one tag with options `{"tag":"go"}` | Lobsters score |
| NASA APOD | Astronomy Picture of the Day | none |

**Fields:**

| Field | Meaning |
|---|---|
| section | Which section the source's items appear under (and which share they count toward when balancing) |
| mode | **followed**: every post goes in, first, up to the max. **ranked**: posts compete for the remaining slots |
| weight | Multiplies the rank score. With section balancing it only orders items *within* the section |
| max per edition | Most items from this source in one edition (0 = no limit). See also [fill to cap](#fill) |
| min score | HN points / Lobsters score threshold; ignored for feeds |
| max age | Posts older than this are never stored or included. Older posts in a feed's history are skipped when the source is added |
| title must match / must not match | Filter on the **title only**: plain text (case-insensitive substring) or `/regex/` (case-insensitive) |
| only include posts that match a boost rule | With this on, a post needs at least one matching [boost rule](#rules) to be considered |
| options | JSON; currently only Lobsters `tag` |
| enabled | Disabled sources are not fetched and their items are not offered |

**Source health:** the sources list shows *pool* (items collected and waiting for the next edition), *last ok*, *last new* (when the source last produced anything new; weeks of silence may mean the feed moved) and *status*: *ok*, *pending* (not fetched yet), *off*, or what went wrong with the last fetch in plain words (e.g. "Couldn't look up the site's address (temporary DNS problem)"; the full technical error stays in the container log). A failed source is fetched again at its next interval; to try sooner, press **retry** next to the error (or *retry now* on the source's page): it fetches right away (up to 20 s) and says whether the source works again. Saving a source also schedules a fetch within a minute. Known items are refreshed on every fetch (score, comment count, title).

**Choosing a mode:** use *followed* for low-volume sources where you want every post (roughly under one post a day), *ranked* for busy sources where you only want the best. Give every followed source a max so a burst (e.g. several releases at once) cannot crowd an edition.

## Rules {#rules}

Rules match a post's **title and summary**, case-insensitive, as plain text or `/regex/`. A rule applies to all sources or to one.

- **boost** adds its weight to the post's 0–1 base score; boosts stack.
- **mute** removes the post from consideration.
- A source with *only include posts that match a boost rule* ignores posts that match no boost.

Prefer source-specific rules: a global boost for a common word (e.g. `data`) also lifts unrelated posts from every other source.

## How items are chosen {#selection}

1. **Filter:** too old (max age), below min score, failing the title filters, muted, duplicates, or (with *only include…*) matching no boost: such posts are not considered.
2. **Score:** posts with a score (HN, Lobsters) get their percentile among that source's posts of the last 7 days (0–1); others get recency (1 for brand new, falling to 0 at max age). Rank = weight × (base + boosts).
3. **Select**, honouring each source's max and the edition cap ("items per edition"):
   - **Balancing off:** followed posts first (newest first), then ranked posts by rank across all sections.
   - **Balancing on:** see [section balancing](#balance).
4. **Fill to cap** (if on): see [fill](#fill).
5. Everything else is **cut**. The why line names the limit: `cut: source max reached`, `cut: edition cap reached` (with balancing: `section Tech had 5; cut: edition cap reached`).

### Fill to cap {#fill}

*Settings → fill to this number* (default on). When sources' own maxes leave the edition below the cap, the free slots go to the best-ranked items that were cut **only** because their source hit its max. The why line says `filled past source max`. Fill never exceeds the cap. With balancing on, fill is the last step and shares the free slots between sections by their share (see below), so it cannot turn into "more of the busiest source".

### Section balancing {#balance}

*Settings → balance editions by section share* (off by default). Each section has a **share**: a relative number (e.g. Tech 3, Industry 2, Sports 0.5). Shares do not need to add up to anything. With balancing on, an edition is filled in this order:

1. **Followed posts**, newest first, up to each source's max. They are always shown (while the edition has room) and count toward their section, even if that takes the section past its share.
2. **Main pass:** each next slot goes to the section furthest below its fair share, i.e. the section with the largest `share ÷ (2 × slots so far + 1)` (the Sainte-Laguë rule). That section contributes its best remaining item (within source maxes).
3. **Leftovers**, by the same rule: first sections with **share 0** (only when other sections ran out), then, if fill is on, items over a source's max: positive shares first, then share 0.
4. Everything else is cut.

Ties go to the section whose next item ranks higher, then to the section listed first.

**Consequences, by design:**

- **Unused slots flow to the others.** A section with too few items never leaves a gap; its slots go to the others in proportion to their shares.
- **It scales.** Change the cap and every section's slots follow; no numbers to re-balance.
- **Weight and rules only order items within a section.** Sections no longer compete with each other on rank (an RSS post's recency and an HN post's percentile are not comparable anyway).
- **Share 0** marks a "nice to have" section: it appears only on days when the others could not fill the edition.
- **Sources without a section** count toward a section named *Other* if one exists (otherwise their own share of 1), and are shown under *Other*.
- **The why line** shows the section and slot (`section Tech #3`), or `leftover: share-0 section`.

**Settings table:** each section has an order, a name, a share and a live **slots** column: its part of a full edition with the current cap if every section had plenty of items (it updates as you type, including the cap). The real edition differs when sections are short of items. Renaming a section keeps its sources; clearing a name deletes the section (its sources become unsectioned); empty rows at the bottom add sections.

**Tuning:** Admin → Stats → *By section* compares each section's average shown items with its target. A section that is **often starved** (fewer items offered than its target) needs another source or a smaller share; raising its share will not help.

## Stats {#stats}

Admin → Stats shows every source over 7, 30 or 90 days (capped by *keep stats*). Click a column to sort, a source for its detail page.

| Column | Meaning |
|---|---|
| fetched/day | Items first seen per day over the last 7 days, including duplicates and items that never reach an edition |
| offered/day | Items that reached an edition (shown + cut) per day |
| shown/day, shown/ed | Shown per day / per edition (with the source's max) |
| cut | Share of offered items that were cut |
| opened | Share of shown items you opened |
| marked read | Share of shown items marked read without opening |
| untouched | Share of shown items neither opened nor marked (includes the current, unread edition) |

Short histories (a new install or source) are averaged over the days they really cover. *fetched* only covers 7 days because raw items are purged after about a week; everything else comes from long-lived stats records (*keep stats* days, default 90).

The **source page** shows the windows side by side, how many of its items were cut by its max, by a full edition, or filled past its max (retained editions only), and a 14-day table. Rule of thumb: many "source max reached" plus a high open rate → raise its max; mostly untouched or marked read → lower its max or weight, add filters, or remove it.

## Settings {#settings}

| Setting | Default | Notes |
|---|---|---|
| edition times | `08:00`, `16:00` | See [editions](#editions) |
| time zone | `America/New_York` | IANA name |
| items per edition | 20 | 1–200 |
| fill to this number | on | See [fill](#fill) |
| layout | sections | *sections* groups by section; *list* is one list in edition order |
| sections | – | Order, names, shares, balancing switch; see [balance](#balance) |
| keep editions | 7 days | 1–60 |
| keep stats | 90 days | At least *keep editions* |
| stay signed in | 30 days | Session length |
| late build window | 6 h | 0–24; see [editions](#editions) |

**Export / import:** *download config* saves sources, sections (with shares), rules and settings as JSON (no items, no passkeys). Import merges: sources are matched by name and updated, new ones added; sections are added; rules are added unless an identical one exists. Settings absent from an older file keep their current values. A seed file (`NEWSFEED_SEED`) is imported once, only while the database has no sources.

## Security and sign-in {#security}

- **Passkeys only**, no passwords. The first passkey is added through an **enrollment link** valid for 24 hours: it is printed in the log at the first start (when no passkey exists) or created with `newsfeed admin enroll`.
- **Recovery codes:** 10 one-time codes are shown once, after the first passkey. Each can sign you in once; then add a new passkey. Admin → Security can replace them.
- **Throttling:** 10 failed sign-in attempts within 15 minutes block further attempts until the window passes.
- **Sessions** last *stay signed in* days; Admin → Security lists and revokes them. Cookies are `SameSite=Lax`, and `Secure` when the origin is https.
- **Cross-site requests:** every form post must come from the app's own origin (checked via `Origin`, or `Sec-Fetch-Site` when browsers send `Origin: null`).
- **Fetching:** sources are fetched only from public IP addresses (no internal hosts), with at most 5 redirects and a size limit.
- **Headers:** a strict Content-Security-Policy (scripts only from the app), no framing, `same-origin` referrers.

## API and monitoring {#api}

All API calls use the **widget token** (Admin → Security → Dashboard widget) as `Authorization: Bearer <token>`. Only its hash is stored; replacing or revoking it takes effect immediately (anything using the old token, e.g. a dashboard and a monitor, must be updated together).

| Endpoint | Auth | Returns |
|---|---|---|
| `GET /healthz` | none | `200 ok` if the database answers |
| `GET /api/widget` | token | JSON counts: `unread`, `total`, `edition`, `backlog`, `sources_failing`. No titles or links |
| `GET /api/health` | token | `200 ok`, or `503` with one line per problem |

`/api/health` reports an edition as missing 15 minutes after its time (if it is never built, the check stays at 503 until the next edition exists), and every enabled source that has been failing for **12 hours** (no successful fetch in 12 h, or none since it was added 12+ h ago), with the same plain-words reason as the sources list. One-off errors (a DNS hiccup, a brief outage) clear on the next fetch or a *retry* long before that, so they don't page you; the sources list still shows every error at once. The widget's `sources_failing` uses the same 12-hour rule. A monitor needs only the status code; the body carries the reason.

## Running it {#running}

| Command | Purpose |
|---|---|
| `newsfeed` or `newsfeed serve` | Run the app |
| `newsfeed admin enroll` | Print a new 24-hour passkey enrollment link |
| `newsfeed healthcheck` | Exit 0 if the local app answers (used by the container health check) |
| `newsfeed version` | Print the version |

| Variable | Default | Meaning |
|---|---|---|
| `NEWSFEED_ORIGIN` | `http://localhost:8080` | Public URL; passkeys are bound to its host name |
| `NEWSFEED_ADDR` | `:8080` | Listen address |
| `NEWSFEED_DATA` | `/data` | Directory of the SQLite database |
| `NEWSFEED_SEED` | – | Config file imported once while there are no sources |

**Data:** one SQLite database. Every hour the app purges editions older than *keep editions*, items that were never placed in a retained edition once they are past their source's max age (so a feed cannot re-add them), stats older than *keep stats*, and expired sessions and enrollment links. Database changes are applied automatically at start and only ever add to the schema.

## Not built yet {#planned}

These were discussed and are intended, but do not exist yet:

- **Collections** (save items to named lists).
- **Same story, different URLs:** headline-similarity dedup (e.g. the same story on HN and Lobsters linking different pages), and a boost for stories covered by several sources.
- **Summaries only when the title is not descriptive** (today a summary is shown whenever the feed has one).
- **Time-slot editions:** sources limited to some editions (e.g. games in the evening), and per-slot caps.
- **Per-source "may fill free slots"** switch.
- **Video sources** (e.g. YouTube Shorts only when relevant), thumbnail caching, offline reading (service worker), learning from feedback.
