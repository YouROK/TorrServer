# Manual disk cache

Use **Cache to disk** in a torrent's details to queue all its files, or use the
button beside a file in the playlist or **All files**. Waiting files have up/down
controls which move them within the shared server queue. The active file finishes
before the next one starts. Repeated requests merge with accepted jobs.

The manual cache is independent of the normal playback cache. Its default limit
is **1024 MB** (1024 × 1024 × 1024 bytes). Its default directory is `manual-cache`
inside TorrServer's data directory (`-d`). Both settings are available in the web
interface; an empty path restores the default. The ordinary cache keeps its RAM
or disk mode and its existing eviction behavior.

Only complete, hash-verified torrent pieces enter the disk cache. Adjacent files
share their boundary pieces, while each file's percentage counts only bytes
inside that file. A blue marker identifies disk pieces on both cache maps;
ordinary fill and reader/priority borders retain their meanings. Playback first
uses disk pieces and downloads missing data through the regular cache. The same
BitTorrent client also reuses verified regular pieces and can seed disk pieces
while the torrent remains active and uploading is enabled.

Completed pieces survive client/server restarts. A saved magnet keeps the
metadata learned during manual caching so cached ranges are playable without
peers after a restart. Unfinished `.part` files are discarded when the store
opens. Restarting the client clears the queue. Removing
a torrent cancels its jobs but keeps verified pieces until eviction or explicit
clearing. **Clear cache** asks for confirmation, cancels that torrent's active and
waiting jobs, and deletes its manual pieces; other torrents continue normally.
Applying a smaller limit trims the store during the settings-induced restart.

## Capacity and eviction

The cache evicts pieces that have not been read for the longest time and saves
that order on clean shutdown. Pieces of the active selection are protected when
that selection fits the limit. A larger
file is processed completely using rolling eviction, so its retained percentage
can remain below 100% after the job finishes. An individual torrent piece must
fit the limit. Job progress measures processing of the selected pieces; file
percentages always measure verified data still present on disk.

The UI shows global usage/limit, explains automatic eviction, warns when the
selected file or torrent cannot fit, and reports bytes evicted since the store
opened. Percentages and maps refresh after eviction and clearing.

This visible automatic policy is recommended for a streaming cache. Alternatives
are confirmation before eviction (more interruptions when queuing many files),
or pinned files (requires a separate reserved-space policy and handling a full
cache). Neither alternative is enabled by this implementation.

## API

Authenticated `POST /cache` requests use these JSON actions:

- `{"action":"get","hash":"<infohash>"}` returns regular cache stats plus
  `ManualCache`, `ManualPieces`, and `ManualFileBytes`.
- `{"action":"preload","hash":"<infohash>","index":0}` queues every file.
  A positive `index` queues the corresponding file ID from `file_stats`.
- `{"action":"move","hash":"<infohash>","index":2,"direction":"up"}`
  moves a waiting file one global position; `down` moves it later. The active
  job cannot be moved. A file no longer waiting returns HTTP 409.
- `{"action":"clear","hash":"<infohash>"}` clears this torrent's manual cache.

`ManualCache` includes `Running`, `RunningIndex`, global waiting positions in
`Queued`, `Loaded`/`Target` job bytes, torrent `Cached` bytes, global
`Used`/`Capacity`, cumulative capacity `Evicted` bytes, and `Error`.
There can be at most 1024 waiting jobs; an overlarge request fails atomically
with HTTP 429. A magnet without metadata temporarily occupies index 0, then
expands into separate files at its original queue position.
