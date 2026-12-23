# Content API

A stable, public, read-only JSON API at `/api/v1`. The UI and the MCP server use the same layer, and homelab scripts can
use it too. It needs no account. Responses allow every origin (`Access-Control-Allow-Origin: *`, no credentials).

The machine-readable spec is at [`/api/v1/openapi.json`](../internal/content/openapi.json) (OpenAPI 3.1). The **API**
link in the app's footer (`/developers`) sums this up with your server's address filled in.

## Naming collections

Wherever a `collection` goes, use either:

- the **alias**, such as `wikipedia_en_all_maxi`: always the newest installed version. Links in responses keep the alias,
  so they follow updates.
- a **dated name**, such as `wikipedia_en_all_maxi_2026-08`: that version only. Its responses never change and are
  cached as immutable.

`GET /api/v1/collections` lists both for every installed version. Endpoints that take `collection` default to the newest version of
every pack; repeat `collection` to choose several.

## Endpoints

| Endpoint                                                                | Returns                                                                                                                                                        |
| ----------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `GET /collections`                                                      | Every installed version: name, alias, title, language, date, counts, size.                                                                                     |
| `GET /suggest?q=&collection=&limit=`                                    | Titles starting with `q`, tolerating typos. Up to 20.                                                                                                          |
| `GET /search?q=&collection=&lang=&start=&count=`                        | Full-text search: title, path, snippet, word count, total. Up to 50 per page.                                                                                  |
| `GET /article/{collection}/{path}?format=json\|markdown\|html&section=` | A cleaned article: title, lead, table of contents, sanitized HTML, source and license. An empty path (`/article/{collection}/`) is the collection's main page. |
| `GET /random?collection=`                                               | A random article.                                                                                                                                              |

Errors are JSON: `{"error": "…"}` with a 4xx or 5xx status. A 503 with `Retry-After` means kiwix-serve is still
starting; a 502 means it failed to answer.

### Suggestions

Search-as-you-type uses a title index built for every ZIM (see [Operations](operations.md)). Exact prefix matches come
first. When there aren't enough, queries of 4 to 7 characters also match titles one typo away, and longer ones two
typos away (a swapped pair of letters counts as one). Case, accents and punctuation don't matter. Each article appears
once; `redirect_from` names the alternative title that matched.

```json
{
  "query": "bowlnie",
  "results": [
    {
      "collection": "wikipedia_en_all_maxi",
      "title": "Bowline",
      "path": "Bowline",
      "url": "/wiki/wikipedia_en_all_maxi/Bowline"
    }
  ]
}
```

Until a collection's index is built (right after it's installed or after an upgrade), its suggestions come from kiwix-serve,
without typo tolerance. If kiwix-serve can't answer for such a collection, the collection is left out; the request fails only when
no collection could answer.

### Search

kiwix-serve searches several collections at once only if they share a language, and at most `SEARCH_LIMIT` (default 4) collections.
Without `collection`, the newest version of every pack in `lang` (an ISO 639-3 code such as `eng`) is searched. The request
fails with 400 when those packs are in different languages (send `lang`) or are more than `SEARCH_LIMIT` (send `collection`),
so clients should normally name the collections to search.

`snippet` is HTML: the matching text with `<b>` around the search terms. Lorehouse removes every other tag, so it's safe
to render as HTML; or strip the tags for plain text.

### Articles

```sh
curl https://lorehouse.example.com/api/v1/article/wikipedia_en_all_maxi/Bowline
curl 'https://lorehouse.example.com/api/v1/article/wikipedia_en_all_maxi/Bowline?format=markdown&section=Variants'
```

- Redirects are followed: `path` is the article's own path and `redirected_from` the one you asked for. Paths with
  `.` or `..` segments are rejected with 400.
- `toc` lists the headings with their `id`s; `section=<id>` returns just that section, with its subsections.
- `html` is sanitized: no scripts, styles or event handlers. Links point at `/wiki/{collection}/{path}` and images at
  `/kiwix/raw/{dated collection}/…`.
- `format=markdown` drops images and citation markers, makes links absolute, and ends with the source and license.
  It suits language models.
- `source_url`, `license` and `attribution` come from the page. Wikipedia text is CC BY-SA: keep the attribution when
  you reuse it.

Responses carry an `ETag`; send it back in `If-None-Match` to get a 304, answered without reading the article again.

## Caching

| Response                      | `Cache-Control`                       |
| ----------------------------- | ------------------------------------- |
| Article of a dated collection | `public, max-age=31536000, immutable` |
| Article by alias              | `public, max-age=60`                  |
| Suggestions and search        | `public, max-age=60`                  |
| Collections                   | `no-cache`                            |
| Random, errors                | `no-store`                            |

Processed articles are also kept in memory (64 MiB), so repeated reads don't hit kiwix-serve. At most one
article per CPU is fetched and cleaned at a time; the rest wait their turn.

## Rate limits

Per client IP, with a burst of a sixth of the per-minute allowance. Every request counts against `REQUEST_RATE`,
whatever it asks for (pages, assets, images, the API, health checks); these count against a tighter limit too:

| Endpoints                                                            | Limit                            |
| -------------------------------------------------------------------- | -------------------------------- |
| Every request                                                        | `REQUEST_RATE`, default 1200/min |
| `/api/v1/search`, `/api/v1/random`, `/kiwix/search`, `/kiwix/random` | `SEARCH_RATE`, default 30/min    |
| `/api/v1/suggest`, `/kiwix/suggest`                                  | `SUGGEST_RATE`, default 300/min  |
| `/api/v1/article`                                                    | `ARTICLE_RATE`, default 120/min  |
| `/auth/login`, `/auth/callback`, `/auth/logout`                      | `AUTH_RATE`, default 30/min      |

MCP has its own limits, set in Settings (see [MCP](mcp.md)), and `/api/me` limits each signed-in user.

Over the limit, the answer is 429 with `Retry-After`.

Article requests with `Purpose: prefetch` count against a separate bucket of the same size. The reader sends it when
the pointer rests on a link (for 100 ms, at most two at a time), so prefetching never uses up the allowance for
opening articles.

## Browser search

`/opensearch.xml` lets browsers add Lorehouse as a search engine, with address-bar suggestions from
`/api/v1/suggest?format=opensearch`. The UI links it, so most browsers offer it after a visit.

## Your data (`/api/me`)

Signed-in users' bookmarks, reading list, history and preferences live under `/api/me`. These endpoints need the
session cookie; writes also need the `X-CSRF-Token` from `GET /api/me` and a same-origin `Origin`, so they're meant for
the UI rather than scripts. Responses are `private, no-store`.

| Endpoint                                                    | Does                                                                        |
| ----------------------------------------------------------- | --------------------------------------------------------------------------- |
| `GET /api/me`                                               | Profile, `is_admin`, `history_paused`, CSRF token.                          |
| `GET /api/me/bookmarks?list=&read=&q=&sort=&limit=&offset=` | A page of your bookmarks or reading list, and the `total`.                  |
| `POST /api/me/bookmarks`                                    | `{"collection", "path", "title", "list", "note"}`; saving twice is a no-op. |
| `PATCH /api/me/bookmarks/{id}`                              | `{"note"}` and/or `{"read": true\|false}`.                                  |
| `DELETE /api/me/bookmarks/{id}`                             | Remove one.                                                                 |
| `GET /api/me/bookmarks/check?collection=&path=`             | Whether an article is bookmarked or on the reading list.                    |
| `POST /api/me/history`                                      | Record a view; ignored while history is paused.                             |
| `GET /api/me/history?before=&before_id=&limit=`             | Views, newest first; page on with the last entry's `viewed_at` and `id`.    |
| `DELETE /api/me/history[?from=&to=]`, `/history/{id}`       | Clear all, a time range (Unix seconds), or one view.                        |
| `PUT /api/me/history/paused`                                | `{"paused": true\|false}`.                                                  |
| `GET\|PUT /api/me/preferences`                              | Theme, font size, width and default collection.                             |
| `DELETE /api/me`                                            | Delete your account and everything in it.                                   |

Bookmarks remember the undated collection name, so they open the newest version, and the version they were saved from. Each
bookmark's `availability` says where it can be read: `current` (in the newest version), `version` (only in the saved
version, which `url` then opens) or `missing`. Bookmark lists take `list=bookmarks|reading`, `read=true|false` (reading list), `q` (in titles and notes), `sort=newest|oldest|title`, and `limit` (default 50, at most 200) with `offset`. Limits: 10,000 bookmarks and 5,000 history entries per user; the
oldest history goes first.

## Admin API (`/api/admin`)

Settings uses these; they need an admin session under 12 hours old, and writes need the CSRF token. Every write is
recorded in the audit trail.

| Endpoint                                                  | Does                                                                       |
| --------------------------------------------------------- | -------------------------------------------------------------------------- |
| `GET /api/admin/status`                                   | Updater state, last 10 runs, disk, installed versions, user totals.        |
| `GET /api/admin/events`                                   | Server-sent events: `progress`, `run`, `library`, `log`, `audit`, `reset`. |
| `GET\|PUT /api/admin/settings`                            | The runtime settings; `PUT` merges a partial document.                     |
| `GET /api/admin/catalog?q=&lang=&category=&start=&count=` | Search the upstream Kiwix catalog.                                         |
| `GET /api/admin/catalog/facets`                           | Its languages and categories.                                              |
| `POST /api/admin/update`                                  | Start an update now (409 if one is running).                               |
| `POST /api/admin/downloads/{file}/pause\|resume\|cancel`  | Control an active download by filename.                                    |
| `POST /api/admin/versions/{file}/pin\|unpin`              | Keep a version regardless of `keep`.                                       |
| `DELETE /api/admin/versions/{file}`                       | Delete a version and its index.                                            |
| `POST /api/admin/index/{file}/rebuild`                    | Rebuild a version's title index in the background.                         |
| `POST /api/admin/notify/test`                             | Send a test notification; returns each channel's result.                   |
| `GET /api/admin/logs?level=`                              | Recent log lines (info and above, without per-request lines).              |
| `GET /api/admin/audit?limit=`                             | The audit trail, newest first.                                             |
| `GET /api/admin/whoami`                                   | Your identity, groups and how the request reached the server.              |
| `POST /api/admin/sessions/revoke-all`                     | Sign everyone out.                                                         |

Updater status includes an `active` array when packs are being processed, with up to two entries. Each entry reports
its pack, phase, file (once known), and download progress when available. The top-level pack fields still summarize
one active pack, preferring a download.

Events carry an `id`; a client that reconnects with `Last-Event-ID` gets what it missed, or a `reset` event when that's
too old, after which it should refetch the status.
