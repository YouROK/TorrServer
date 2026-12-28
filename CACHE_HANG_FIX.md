# MatriX.153-cache.4: full-download status stalls

## Cause and changes

A captured stalled-process stack showed the progress sampler holding the
TorrServer torrent mutex while waiting in Cache.GetState -> Torrent.PieceState
for the torrent client's read lock. HTTP list/status handlers queued behind the
same TorrServer mutex. The client's connection writer was scanning pending
chunks under its write lock. Repeated progress ticks also accumulated waiting
goroutines.

Two paths amplified each other on a large full download:

1. After reaching a peer's request-window limit, fillWriteBuffer stopped the
   current chunk iterator but continued iterating later pieces. The scheduler
   now stops the outer iterator too, before scanning any more chunks.
2. Every one-second progress sample built a full cache map and acquired the
   client lock separately for every stored piece just to obtain Filled.
   FilledBytes now obtains this byte count without a priority snapshot, and
   the watch loop runs at most one progress sample at a time.

Cache file format, cache paths, retention flags and per-torrent policy format
are unchanged. Existing protected movie files remain in their original mount.

The patched torrent dependency is checked in under server/third_party/torrent
with its original MPL-2.0 license and a local go.mod replacement. Docker and
normal Go builds use the same source. See its LOCAL_CHANGES.md.

## Validation

- TestFullRequestWindowDoesNotReadUnusedTail fails before the scheduler change
  by examining an unnecessary tail piece; it passes after the change.
- Existing choke/Allowed Fast, unchoke, interest, message-buffer and upload
  behavior tests pass with the change.
- A synthetic 19,513-piece benchmark measured approximately 3.30 ms before
  and 23.4 microseconds after the scheduler change on the same development PC.
  This is a microbenchmark, not a router download-speed guarantee.
- TestFilledBytesDoesNotNeedTorrentPriorityState passes without a client.
- Storage, torrent and API tests pass, including full download, pause without
  peers and preserved playback after reducing cache size and reconnecting.
- Torrent cache policy persistence tests pass. The linux/arm64 build succeeds
  and the RouterOS Docker TAR passes crane validate.

Private diagnostic stacks, router settings and torrent lists are not included
in this source tree. Real-device validation must additionally check version,
HTTP latency, download progress and protected stored bytes after installation.
