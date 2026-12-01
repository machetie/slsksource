# SlskSource

An Ether `stream_source` plugin that finds music on Soulseek through your own
[slskd](https://github.com/slskd/slskd) when no other source has it. It answers
Ether's music searches (Newznab category 3000) with one release per user folder,
and serves the chosen track while slskd is still downloading it.

It is built like RuSource: a small Go service beside Ether, added to Ether by its
manifest URL over HTTPS.

## What it needs

- slskd, logged in to Soulseek, with an API key.
- Read access to slskd's downloads and incomplete folders (the service runs in the
  `slskd` group).
- Ether 0.3.21 or later, and a music plugin that plays releases answered by a source
  plugin.

## How a play goes

1. Ether calls `GET /ether/search?query=...&category=3000`. SlskSource runs up to
   three Soulseek searches side by side (the query as typed or as plain words, a
   wider one without edition words, one without bracketed text and "feat." credits)
   and answers with the folders that hold audio files, named "Artist - Album [FORMAT]".
   Ether waits about 3 s, so the answer is whatever has arrived after 2.5 s; the
   search goes on in the background and the same query asked again (within 2
   minutes) is answered from the same growing result, never by a second search.
   When the query names a track, a large or loose folder is cut down to the files
   that match it. Background searches (`purpose=warmup` and the like) are answered
   with nothing and never reach Soulseek.
2. `GET /ether/files/{id}` lists a release's files.
3. `GET /ether/open/{id}?fileIndex=N` asks slskd for the file and answers a
   `/play/{id}/N` address at once.
4. `GET /play/{id}/N` sends the bytes: from the finished file if slskd has it, and
   otherwise from the file slskd is writing, waiting for the bytes still to come.

## Settings

Entered in Ether under Plugins > SlskSource: the slskd address and API key, slskd's
downloads and incomplete folders, whether to answer with lossless releases only, and
how many releases to answer a search with.

## Search timing and budget

Set in the service's environment (a duration such as `2.5s` or `2m`, or plain
seconds). Unset means the default.

| Variable | Default | Meaning |
| --- | --- | --- |
| `SLSKSOURCE_FIRST_ANSWER` | `2.5s` | How long a request waits before it answers with what has arrived. |
| `SLSKSOURCE_SEARCH_WAIT` | `6s` | How long one Soulseek search runs at most (it goes on after the first answer). |
| `SLSKSOURCE_SEARCH_QUIET` | `5s` | Quiet time without a new response before slskd calls a search complete. |
| `SLSKSOURCE_CACHE_TTL` | `2m` | How long a query's result is reused. |
| `SLSKSOURCE_SEARCH_BUDGET` | `24` | Searches sent to slskd per window; the network bans heavy searchers. |
| `SLSKSOURCE_SEARCH_WINDOW` | `220s` | The window of the budget. |
| `SLSKSOURCE_ALT_START_AFTER` | `3s` | When the source in use has sent nothing this long after slskd took the request, the next alternate peer is asked as well (0.5 s to 30 s; no effect at or above the 9 s first-byte wait). |
| `SLSKSOURCE_ALT_PARALLEL` | `2` | Peers asked at once for one file (1 to 5); the first to deliver bytes wins and the others are cancelled. `1` asks one at a time. |

Only searches that reach slskd count against the budget; answers from the cache are
free. A search that slskd did not start (refused with 429 or 409, any other error
on starting it, or not reachable) is given back; a search it accepted is never given
back. While slskd answers that it is not connected to Soulseek, new searches fail at
once for 5 s without asking it again.

Each setting has bounds: `SLSKSOURCE_FIRST_ANSWER` 0.2 s to 10 s, `_SEARCH_WAIT` 1 s to
60 s, `_SEARCH_QUIET` 0.5 s to 30 s, `_CACHE_TTL` 5 s to 1 h, `_SEARCH_BUDGET` 1 to 200,
`_SEARCH_WINDOW` 10 s to 1 h. A value that is not understood, not finite or out of
range is logged (variable, value) and the default is used.

## Build and test

```sh
go test ./...
go build ./cmd/slsksource
```

License: GPL-3.0-only.
