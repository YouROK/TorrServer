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

## Router validation after installation

Ten minutes of continuous full download completed with 285 list/policy checks
and 19 cache-chart checks. Maximum response times were 150 ms for the list,
62 ms for policy and 470 ms for the chart. Downloaded bytes increased by
843087872 (about 804 MiB); no stall occurred during this bounded observation.
Pause returned in 817 ms and resume in 26 ms. Keep stayed enabled, stored
bytes did not decrease, and downloading was left active.

A previously saved torrent still had 21996469876 stored bytes in 1312 pieces.
This checks stored size, not a complete content rehash or full playback.
The installed binary SHA256 matched the release binary; global settings and
the 14-torrent list were preserved. Movie data stayed in the original mount.

Linux race-detector, low-space conditions and large multi-file downloads still
need separate validation. This observation does not guarantee all stalls are
eliminated. UI assets are unchanged from cache.3; its UI tests/build were not
rerun for this backend-only change.

Private diagnostic stacks, router settings and torrent lists are not included
in this source tree.