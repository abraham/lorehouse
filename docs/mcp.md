# MCP

Lorehouse is a [Model Context Protocol](https://modelcontextprotocol.io) server at `https://<your PUBLIC_URL>/mcp`, so AI
assistants and agents can search and read your library. It's anonymous and read-only, and it can't see anyone's
bookmarks or history.

The transport is streamable HTTP, without sessions: every request stands alone and gets a JSON answer. The **API**
link in the app's footer (`/developers`) shows the address and the client setups below for your server.

## Tools

| Tool               | Arguments                                                 | Returns                                                                          |
| ------------------ | --------------------------------------------------------- | -------------------------------------------------------------------------------- |
| `list_collections` |                                                           | Installed collections and versions                                               |
| `suggest_titles`   | `prefix`, `collection?`, `limit?` (≤ 20)                  | Articles whose title starts with `prefix`; tolerates typos                       |
| `search`           | `query`, `collection?`, `limit?` (≤ 20)                   | Full-text matches with snippets (default collection: the largest)                |
| `get_summary`      | `collection`, `path`                                      | The introduction as plain text                                                   |
| `get_sections`     | `collection`, `path`                                      | The table of contents, with section ids                                          |
| `get_article`      | `collection`, `path`, `section?`, `max_chars?`, `offset?` | Markdown, 8,000 characters at a time (up to 50,000); continue with `next_offset` |
| `random_article`   | `collection?`                                             | A random article                                                                 |

Collections are named as in `list_collections`: `wikipedia_en_all_maxi` is always the newest version, and a dated name
(`wikipedia_en_all_maxi_2026-08`) is one version. Every article result carries its Lorehouse `url`, the original
`source_url`, the `license` and the attribution text; Wikipedia is CC BY-SA, so keep them when you quote.

There's also a resource template, `lorehouse://{collection}/{+path}`, which returns a whole article as Markdown (e.g.
`lorehouse://wikipedia_en_all_maxi/Bowline`).

## Connect a client

Use your `PUBLIC_URL` with `/mcp` on the end. The examples use `https://lorehouse.example.com/mcp`.

**VS Code** (GitHub Copilot): add it to `.vscode/mcp.json` in a workspace, or to your user `mcp.json`
(**MCP: Open User Configuration**):

```json
{
  "servers": {
    "lorehouse": { "type": "http", "url": "https://lorehouse.example.com/mcp" }
  }
}
```

**Cursor**: `~/.cursor/mcp.json`, or `.cursor/mcp.json` in a project:

```json
{
  "mcpServers": {
    "lorehouse": { "url": "https://lorehouse.example.com/mcp" }
  }
}
```

**Claude Code**:

```sh
claude mcp add --transport http lorehouse https://lorehouse.example.com/mcp
```

**Claude Desktop**: its custom connectors connect from Anthropic's cloud, which can't reach a homelab. Run the
`mcp-remote` bridge on your computer instead (needs Node.js), in `claude_desktop_config.json`:

```json
{
  "mcpServers": {
    "lorehouse": { "command": "npx", "args": ["-y", "mcp-remote", "https://lorehouse.example.com/mcp"] }
  }
}
```

If Lorehouse uses a certificate from your own CA, the client's runtime has to trust it (for Node-based clients,
`NODE_EXTRA_CA_CERTS=/path/to/ca.crt`).

## Limits and the switch

Admins can turn MCP off and set its limits in **Settings → MCP** (`mcp` in `config.yaml`):

| Setting                  | Default | Over the limit                          |
| ------------------------ | ------- | --------------------------------------- |
| `mcp.enabled`            | true    | Off: `/mcp` answers 404                 |
| `mcp.rate_per_min`       | 60      | Per client IP; 429 with `Retry-After`   |
| `mcp.concurrency_per_ip` | 4       | Requests in progress per IP; 429        |
| `MCP_MAX_INFLIGHT` (env) | 32      | Requests in progress from everyone; 429 |

Changes apply at once. Browsers may only call `/mcp` from Lorehouse's own pages: requests with any other `Origin`
(including `null`) get 403, which blocks DNS-rebinding attacks from web pages. Clients that aren't browsers send no
`Origin` and aren't affected.

MCP is meant for your own network. Anyone who can reach `/mcp` can read the library through it, as they can through
the website; if Lorehouse is exposed to the internet, consider turning MCP off.

Metrics: `lorehouse_mcp_tool_calls_total{tool,result}` and `lorehouse_mcp_rejected_total{reason}` (`disabled`,
`origin`, `rate`, `concurrency`).
