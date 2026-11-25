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

1. Ether calls `GET /ether/search?query=...&category=3000`. SlskSource runs one
   Soulseek search, waits for slskd to call it complete (a few seconds), and answers
   with the folders that hold audio files. The same query within 30 minutes is
   answered from memory. Background searches (`purpose=warmup` and the like) are
   answered with nothing and never reach Soulseek.
2. `GET /ether/files/{id}` lists a release's files.
3. `GET /ether/open/{id}?fileIndex=N` asks slskd for the file and answers a
   `/play/{id}/N` address at once.
4. `GET /play/{id}/N` sends the bytes: from the finished file if slskd has it, and
   otherwise from the file slskd is writing, waiting for the bytes still to come.

## Settings

Entered in Ether under Plugins > SlskSource: the slskd address and API key, slskd's
downloads and incomplete folders, whether to answer with lossless releases only, and
how many releases to answer a search with.

## Build and test

```sh
go test ./...
go build ./cmd/slsksource
```

License: GPL-3.0-only.
