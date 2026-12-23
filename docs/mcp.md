# MCP server

peeq serves its library to MCP clients (loom, or any other MCP-capable tool) at
`POST /mcp`: search over transcripts, summaries, chapters and in-depth analyses,
plus listing every video, reading one video or its transcript, and adding YouTube
videos to the download queue (`add_videos`, the only tool that writes).

## Protocol

- Stateless Streamable HTTP, one endpoint, JSON responses only (no SSE stream, no
  session). `GET`/`DELETE` answer `405`.
- **2026-07-28** clients: `server/discover`, `tools/list`, `tools/call`. Every
  request carries `params._meta["io.modelcontextprotocol/protocolVersion"]` plus the
  `MCP-Protocol-Version`, `Mcp-Method` and (for `tools/call`) `Mcp-Name` headers
  (`=?base64?…?=` values are decoded). Mismatch → `400` / `-32020`; unsupported
  version → `400` / `-32022` with `data.supported`; unknown method → `404` / `-32601`.
  Results carry `resultType: "complete"` and `_meta["io.modelcontextprotocol/serverInfo"]`;
  `server/discover` and `tools/list` carry `ttlMs: 900000`, `cacheScope: "private"`.
- **Older clients** using `initialize` (2025-03-26, 2025-06-18, 2025-11-25) are
  answered without a session id; `notifications/initialized` → `202`, `ping` → `{}`.
- Unknown tool → `-32602` on HTTP `200`. A tool that fails or gets bad arguments
  answers a normal result with `isError: true` and a readable message.
- Request body limit 1 MiB. Each tool's text is capped at 24 KB; a tool call is
  bounded at 25 s.
- A request with an `Origin` header other than peeq's public origin (`https://<PUBLIC_FQDN>`; `http://<BACKEND_ADDR>` in dev mode) → `403`.
  Server-to-server calls send none.

## Token

`BACKEND_MCP_TOKEN` is the bearer secret. Unset → `/mcp` is not mounted (`404`). Links in results are absolute, built on peeq's public URL (oidc mode refuses to boot without `PUBLIC_FQDN`).
It is deliberately **not** the extension's API token from Settings: that token
may only write a cookie, this one reads the library and queues downloads.
Since `add_videos` acts, give the token only to a client that asks the user before
calling a tool that writes (loom with `confirm`, below).

```sh
openssl rand -base64 32
```

Put the value in peeq's `.env` as `BACKEND_MCP_TOKEN=…` and the same value in
loom's `.env` as `PEEQ_MCP_TOKEN=…`, then restart both. Missing or wrong token →
`401` with `WWW-Authenticate: Bearer`.

## loom

`conf/mcp.json`:

```json
{
  "mcpServers": {
    "peeq": {
      "type": "http",
      "url": "${PEEQ_MCP_URL}",
      "headers": { "Authorization": "Bearer ${PEEQ_MCP_TOKEN}" },
      "users": "${BACKEND_PEEQ_USERS}",
      "trustInstructions": true,
      "readOnly": true,
      "confirm": true
    }
  }
}
```

with `PEEQ_MCP_URL=https://peeq.example.com/mcp` in loom's `.env`, and
`BACKEND_PEEQ_USERS` set to the loom accounts that may use this library (search it and add videos): their
loom user id (the `id` loom's `GET /api/me` returns), comma separated.
Usernames and OIDC subjects do not count, and an empty value means nobody.
`trustInstructions` lets peeq's topic hint into loom's system prompt, which is
what makes loom search peeq unprompted on those topics. Keep `readOnly`
and add `confirm`: for a trusted server loom lets an explicit `readOnlyHint: false` beat
`readOnly`, so `add_videos` becomes a confirmation card, called only on the user's
click, while the read tools stay plain reads.

## Authelia

peeq uses Authelia as its OIDC identity provider only; its Traefik router has no
forward-auth middleware, so a bearer request to `/mcp` reaches peeq untouched and
needs no Authelia change. If forward-auth is ever added to that router, add an
`access_control` rule above the `group:Peeq` rule:

```yaml
- domain: peeq.example.com
  resources: ['^/mcp$']
  policy: bypass
```

peeq still enforces the token.

## Tools

Each tool carries a display title, sent both as `title` and `annotations.title`
(quoted below), for clients to show instead of the name. All but `add_videos` are
`readOnlyHint: true`, `openWorldHint: false`; `add_videos` is `readOnlyHint: false`,
`openWorldHint: true` (it queues downloads from YouTube).

- `search` ("Search your video library") — `query` (required), `channel` (name, @handle or id; case-insensitive,
  typo-tolerant, resolved against the channels list_youtube_channels shows plus any with videos; an unknown one is an error listing the closest names, a listed one with no videos yet says so),
  `channels` (up to 4 of the same, each resolved like `channel`, unioned with `channel` when both are
  given, all in one channel-directory read; `[]` and blank entries are absent, as a blank `channel` is:
  clients send them for optional arguments; one entry that resolves to nothing fails the call with that
  entry's miss, never a search over fewer channels; a channel without videos among others is searched
  past and the result starts `No videos yet in X.`, all of them empty is the no-videos answer (plural
  wording for several); `channel` stays a string: the decoder is strict and clients cache
  `tools/list`), `video_id`
  (search inside one video: the forms `get_video`'s `id` takes, below; up to 12 moments of it instead of
  4, `k` ignored), `watched` / `favorite` (booleans; absent = either, `false` = only videos not watched /
  not favourites; `watched` is the plain flag, a half-watched video counts as not watched), `category`
  (peeq's fixed category enum), `youtube_category` (YouTube's own label, e.g.
  "Science & Technology", "Education"; exact, case-insensitive), `subcategory`
  (a `category/subcategory` key, e.g. `ai/building`: videos labelled with it),
  `channel_subcategory` (same keys: videos from channels labelled with it, the
  only form that reaches caption-only reads; e.g. `sports/cycling` for "videos
  from cycling channels"; case-insensitive, neither is an enum, see the hint below: an unknown key
  is an error listing the whole vocabulary), `after`/`before`
  (`YYYY-MM-DD`, inclusive), `mode` (`hybrid` default: keyword + semantic fused like
  the Search page, no query-understanding model call; `keyword`: literal full-text
  match), `k` (videos, default 6, max 10). If the query cannot be embedded, hybrid
  falls back to keyword-only and says so. If the vector query is too slow for the tool's
  deadline, it does the same and suggests one more try (the note says when to stop: no state is kept). Every filter narrows every lane, keyword mode included.
  A result header ends in ` · watched` / ` · favorite` when the user marked the video so; `get_video`'s
  metadata line too.
- `video_id` is checked before any channel is resolved or lane runs (an empty channel's answer never
  hides an unknown id): one EXISTS on the video's index chunks, a row read only without any. In the
  lanes, the keyword ladder stops at the first rung with hits (its video target is the scoped videos,
  not Ask's 8), so a precise match never runs the OR floor, which under a one-video filter walks every
  match and adds one-word moments. Nothing matching in a searchable video → `Nothing in video "ID"
  matches this search. Call get_transcript to read it, or get_video for its summary.` (other filters
  set: `Or keep video_id and try again without the other filters.`); not `isError`.
  An argument that reduces to no id → `isError` `video_id "…" is not a video id or video link. Use the
  id from a search result.` (no store read). Unknown id → `isError`, the `get_video` text below. A known
  video with nothing indexed (an inbox read, not analysed yet; `list_videos` says why) → `isError`
  `Video "ID" is in peeq but not searchable: nothing of it is indexed yet. Call get_video for its
  details or get_transcript for its transcript.` Never "no videos match" for either.
- `get_video` ("Get a video's details and summaries") — `id`: metadata (peeq categories and subcategories, YouTube categories, tags), short summary,
  key points, chapters, in-depth summary, links.
- `get_transcript` ("Read a video's transcript") — `id`, optional `start_seconds`, `end_seconds` (exclusive):
  `[mm:ss] text` lines. A cut transcript ends with the `start_seconds` to request next.
- `id` of both (and search's `video_id`): the bare id (a search item's `id:` line), peeq's own video link
  (`<PUBLIC_FQDN>/video/<id>`, what `sources[].url` carries) or a YouTube video link: watch, youtu.be,
  shorts, live, embed, `/v/`, `m.`/`music.`/`youtube-nocookie` hosts, scheme optional, wrapping `<>`,
  brackets, quotes and trailing punctuation dropped. The MCP helper maps these onto
  `ytdlp.Canonicalize` without loosening it (the download path relies on its strictness). A channel or
  playlist link is no id. An argument that reduces to no id (`[A-Za-z0-9_-]`, at most 32) is answered
  unknown without a store read: store errors carry the id they were asked, so a URL never reaches a log.
- `get_transcript` only: a link's `t=` (`754`, `754s`, `12m34s`, `1h2m3s`; embed `start=`, `#t=`) is
  the start when `start_seconds` is absent; an explicit `start_seconds` wins.
- `list_youtube_channels` ("List YouTube channels in your library") — subscribed channels plus channels whose caption-only reads are
  kept: id, handle, description, video count, top peeq and YouTube categories, the
  channel's subcategories, and a header line naming every channel subcategory in use.
  The video count is every row of the channel, whatever its status; when search reaches fewer
  (searchable = has search-index chunks, the channel page's indexed count) the line reads
  `videos: 9 (5 searchable)`, otherwise plain `videos: 9`. That count is one whole-library scan,
  read for this tool only (never for the hint or a channel-scoped search); when it fails (Warn) a
  header line says "Searchable counts are unavailable right now; …" and every count is plain. The
  first line sizes the library: `Library: 412 videos, 380 searchable (212 h), released 2019-03-02
  to 2026-11-20.` (all rows; runtime of the searchable ones, Ask's `rag.CountVideos`; `published_at`
  span only, rows without one, e.g. scan-seeded, left out). Separate reads, no shared snapshot: the
  total is raised to the searchable count and the listed channels' videos. A failed totals read
  drops only that line (Warn). Every statement is index-only (plan tests in `videos` and `rag`).
- `list_videos` ("List videos in your library") — no query: every video peeq holds, whatever its
  download status (inbox reads and queued ones too), searchable or not. `channel` (resolved and answered
  like search's), `title` (substring, Unicode case-folded: "über" finds "Über", "strasse" "Straße"),
  `after`/`before` (`YYYY-MM-DD`, inclusive, search's release date), `sort` (`newest` default and
  `oldest` by release date, `added_newest` by download time or, never downloaded, when peeq recorded it,
  `title` in Unicode order), `limit`
  (default 25, max 50), `offset` (default 0). For enumerating a channel, finding a video by title or the
  newest additions: search reaches only indexed videos and never matches a title or channel name.
- `add_videos` ("Add videos to your library") — `videos` (required, 1 to 10): `{url, title?}`, `url` a
  full YouTube video link, `title` display-only for the client's confirmation. Each is queued as the Add
  view's paste would be; bare ids, playlists, channels and live streams are refused per video. A video
  with a pending or running download job, or downloaded, is reported and left alone (a retried call
  queues nothing twice; calls are serialized); any other known video (an inbox read, a failed or
  canceled download) is queued again. An empty or over-long list, a blank, over-long (2 KB) or
  control-character url or the same video twice (any link form) refuses the
  whole call.

Subcategories come from `backend/internal/videos/subcategory.go` (fixed, every
category ends in `other`): up to 3 per video from its own category and up to 3 per
channel from any, primary first, labelled by the summarize worker's idle sweep
(inbox reads never get video labels). A channel's labels can be set by hand on its
page; the classifier never overwrites those.

### Auto-search hint

A client may send the instructions and every tool definition along in each turn,
about peeq or not: the definitions are fixed, the instructions bounded by the
vocabulary (under 2.8 KB with every topic in use, well under 1 KB in practice), and
what a tool can answer stays out.

The instructions (`server/discover` and `initialize`) are built per request (reused
for a minute; a failed read keeps the last ones). They name the channels' topics
under "search peeq automatically when the user's question touches these topics", as
the keys the filters take (`ai/models, sports, sports/cycling`): each channel's
primary subcategory, or, unlabelled or labelled `other`, its category. A channel
without videos names none. Never side labels (one space channel's `gaming/playthroughs` would
trigger a search on every gaming question), never channels: those are
`list_youtube_channels`'. The `search` description is fixed. Both once carried the
channel list (cut at 3 KB, so most channels never made it in), and both subcategory
arguments the whole vocabulary as an enum (4.6 of the 11.4 KB tool listing).

Ask's understand step offers `channel_subcategory` too, listing only the keys some
channel carries (a latency-bound gate; refreshed every minute). The user can always
ask explicitly ("search peeq for …", "in channel X …").

## Contract

`tools/call search` result (modern; an older client gets the same without
`resultType`/`_meta`):

```json
{"resultType": "complete",
 "content": [{"type": "text", "text": "- <title> — <channel>, 2026-05-02, category science · youtube: Science & Technology\n   id: ID\n   summary: …\n   [12:34] transcript: …the **matched** words…\n   [03:10] chapter: …\n   summary match: …\n   peeq: https://peeq…/video/ID?t=754  youtube: https://youtu.be/ID?t=754\n- …"}],
 "structuredContent": {"sources": [{"url": "https://peeq…/video/ID?t=754", "title": "<title>",
   "label": "peeq · <channel>", "snippet": "<best match, ≤240 chars>",
   "image": "https://i.ytimg.com/vi/ID/mqdefault.jpg"}]},
 "_meta": {"io.modelcontextprotocol/serverInfo": {"name": "peeq", "version": "…"}}}
```

- Items are unnumbered (`- <title> — …`) and in `sources` order: `sources[i]` ↔ the
  i-th item. The citing client numbers them (loom prints its own `Source [n]` list). One source per video, linking the best match's
  timestamp (no `?t=` when only the summary matched). Other moments are in the text.
- Each item's second line is `   id: <id>`, the id `get_video` / `get_transcript` take: before it, a
  model only saw the id inside URLs and passed those (both links work too, see above).
- `image` is YouTube's public thumbnail (peeq's own thumbnail route needs a session),
  present only when the id has YouTube's 11-character shape.
- `get_video` returns one source for the video; `get_transcript`, `list_youtube_channels` and
  `list_videos` return text only.
- Unknown id → `isError: true` "No video with id "…" in peeq. Use the id from a search result.",
  the same from `get_video` and `get_transcript`. A known video without a transcript (none stored, one
  that does not parse, or none that yields a cue) is a different `isError: true` text naming its title,
  pointing at `get_video` only when the video has a summary. Never the raw download status: `queued`,
  `new` alone mean nothing to a client.
- Logs (Info), `video_id` = the id, or `invalid` when the argument did not reduce to one:
  `get_video` → `mcp: video miss`; `get_transcript` → `mcp: transcript miss` with `reason`
  `unknown_video` / `no_transcript` (+ `status`, the video's download status); `search` with
  `video_id` → `mcp: search video miss` with `reason` `unknown_video` / `not_indexed`. A stored transcript
  that does not parse logs `mcp: transcript unparseable` (Warn) once per call.
- No results → a plain sentence and `"sources": []` (with any filter, `channels`, `watched` and
  `favorite` included: "Try again without some of the filters."; with `video_id`, the sentence above).
- Past the 24 KB cap, trailing items are dropped whole together with their sources and
  the text ends "(N more results omitted; narrow the query)".
- A failed search (deadline, or keyword and semantic lanes both down) is `isError: true`
  "search failed (…)", never an empty result.
- `/video/<id>?t=<seconds>` is the SPA's player deep link; it opens at that moment.

`tools/call list_videos` result: text only, no `structuredContent`.

```text
Videos 1–25 of 312 · channel: Bike Physics · title contains "trail" · sorted by release date, newest first
- <title> — <channel>, 2026-05-02, 12:34
   id: ID
   peeq: https://peeq…/video/ID
   searchable
- <title> — <channel>, 2026-04-01, 1:02:05
   id: ID2
   peeq: https://peeq…/video/ID2
   not searchable: no transcript stored
[287 more videos; keep the other arguments and call list_videos again with offset=25 to continue]
```

- The range counts the items shown. Past the 24 KB cap trailing items are dropped whole and the
  continuation starts right after the last one shown; a page cut by `limit` ends the same way. The last
  page has no continuation line.
- Searchable = the video has search-index chunks (what every search lane reads). Otherwise the reason,
  never a raw status: `no transcript stored` (`download failed, no transcript stored` for a failed
  download), `no captions available` (the caption fetcher gave up), `not analysed yet`, `analysis
  failed`, `no speech in the transcript` (music or ambience), `not indexed yet` (analysed, chunks not
  written).
- Nothing matches → a plain sentence (with filters: "Try again without some of the filters."); an
  `offset` past the end says so with the total. Neither is `isError`. A total below what the page holds
  (the library changed mid-read) is raised to it.
- Store side (`videos.Store.Browse`), one read transaction, never a video row (plan tests): the page
  (with `summary_status`, in `idx_videos_cards` since 0048) and `COUNT(*)` from `idx_videos_cards`
  (an unfiltered count: SQLite's narrowest covering index); then, driven by the page's ids (≤ 50),
  transcript and chunk existence by key. Title match and order use `casefold()` and `COLLATE unicode`,
  registered on every pooled connection (`store/unicode.go`); SQLite's own LIKE, NOCASE, `lower()` stay
  ASCII and unchanged.
- The tool deadline interrupting a statement is "timed out", like a deadline before it.

`tools/call add_videos` result: one text line per video, in argument order, and the
structured items loom's confirmation card reads (`items[i]` ↔ the i-th video):

```json
{"content": [{"type": "text", "text": "queued: https://youtu.be/ID1\nalready queued or downloaded: https://youtu.be/ID2\nrejected: https://www.youtube.com/playlist?list=PL1: Paste a single video link, not a playlist"}],
 "structuredContent": {"items": [{"status": "done", "message": "queued"},
   {"status": "skipped", "message": "already queued or downloaded"},
   {"status": "failed", "message": "Paste a single video link, not a playlist"}],
   "link": {"url": "https://peeq…/activity", "label": "peeq"}}}
```

- `status` is `done` (queued), `skipped` (an active download job, or downloaded) or
  `failed` (`message` says why, one line, query strings stripped). A store failure on
  peeq's side is "could not queue; try again", its cause only in peeq's log; downloads
  not set up at all is "downloads are not configured".
- `link` is peeq's Activity page, where queued downloads show.
- Every video failing is still a normal result; `isError: true` only for a refused call
  (bad arguments).

## Smoke test

```sh
curl -s https://peeq.example.com/mcp \
  -H "Authorization: Bearer $BACKEND_MCP_TOKEN" -H 'Content-Type: application/json' \
  -H 'MCP-Protocol-Version: 2026-07-28' -H 'Mcp-Method: tools/call' -H 'Mcp-Name: search' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search","arguments":{"query":"bike geometry"},"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}'
```

Without the `Authorization` header the same call answers `401`.
