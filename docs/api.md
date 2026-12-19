# Content API

A stable, public, read-only JSON API at `/api/v1`. The UI and the MCP server use the same layer, and homelab scripts can
use it too. It needs no account. Responses allow every origin (`Access-Control-Allow-Origin: *`, no credentials).

The machine-readable spec is at [`/api/v1/openapi.json`](../internal/content/openapi.json) (OpenAPI 3.1).

## Naming books

Wherever a `book` goes, use either:

- the **alias**, such as `wikipedia_en_all_maxi`: always the newest installed version. Links in responses keep the alias,
  so they follow updates.
- a **dated name**, such as `wikipedia_en_all_maxi_2026-08`: that version only. Its responses never change and are
  cached as immutable.

`GET /api/v1/books` lists both for every installed version. Endpoints that take `book` default to the newest version of
every pack; repeat `book` to choose several.

## Endpoints

| Endpoint                                                          | Returns                                                                                |
| ----------------------------------------------------------------- | -------------------------------------------------------------------------------------- |
| `GET /books`                                                      | Every installed version: name, alias, title, language, date, counts, size.             |
| `GET /suggest?q=&book=&limit=`                                    | Titles starting with `q`, tolerating typos. Up to 20.                                  |
| `GET /search?q=&book=&lang=&start=&count=`                        | Full-text search: title, path, snippet, word count, total. Up to 50 per page.          |
| `GET /article/{book}/{path}?format=json\|markdown\|html&section=` | A cleaned article: title, lead, table of contents, sanitized HTML, source and license. |
| `GET /random?book=`                                               | A random article.                                                                      |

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
      "book": "wikipedia_en_all_maxi",
      "title": "Bowline",
      "path": "Bowline",
      "url": "/wiki/wikipedia_en_all_maxi/Bowline"
    }
  ]
}
```

Until a book's index is built (right after it's installed or after an upgrade), its suggestions come from kiwix-serve,
without typo tolerance. If kiwix-serve can't answer for such a book, the book is left out; the request fails only when
no book could answer.

### Search

kiwix-serve searches several books at once only if they share a language, and at most `SEARCH_LIMIT` (default 4) books.
Without `book`, the newest version of every pack in `lang` (an ISO 639-3 code such as `eng`) is searched. The request
fails with 400 when those packs are in different languages (send `lang`) or are more than `SEARCH_LIMIT` (send `book`),
so clients should normally name the books to search.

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
- `html` is sanitized: no scripts, styles or event handlers. Links point at `/wiki/{book}/{path}` and images at
  `/kiwix/raw/{dated book}/…`.
- `format=markdown` drops images and citation markers, makes links absolute, and ends with the source and license.
  It suits language models.
- `source_url`, `license` and `attribution` come from the page. Wikipedia text is CC BY-SA: keep the attribution when
  you reuse it.

Responses carry an `ETag`; send it back in `If-None-Match` to get a 304, answered without reading the article again.

## Caching

| Response                | `Cache-Control`                       |
| ----------------------- | ------------------------------------- |
| Article of a dated book | `public, max-age=31536000, immutable` |
| Article by alias        | `public, max-age=60`                  |
| Suggestions and search  | `public, max-age=60`                  |
| Books                   | `no-cache`                            |
| Random, errors          | `no-store`                            |

Processed articles are also kept in memory (64 MiB), so repeated reads don't hit kiwix-serve.

## Rate limits

Per client IP, with a burst of a sixth of the per-minute allowance:

| Endpoints                                                            | Limit                           |
| -------------------------------------------------------------------- | ------------------------------- |
| `/api/v1/search`, `/api/v1/random`, `/kiwix/search`, `/kiwix/random` | `SEARCH_RATE`, default 30/min   |
| `/api/v1/suggest`, `/kiwix/suggest`                                  | `SUGGEST_RATE`, default 300/min |

Over the limit, the answer is 429 with `Retry-After`.

## Browser search

`/opensearch.xml` lets browsers add Lorehouse as a search engine, with address-bar suggestions from
`/api/v1/suggest?format=opensearch`. The UI links it, so most browsers offer it after a visit.
