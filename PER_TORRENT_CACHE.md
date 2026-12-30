# Per-torrent cache and retained downloads (MatriX.153)

This branch is based on the official MatriX.153 tag. It adds per-infohash
cache size, preload percentage and read-ahead percentage. Empty fields inherit
server defaults; an explicit preload of zero is supported.

## Applying individual settings

Enter the values in the torrent details and press **Save torrent settings**.
A confirmation appears when the server acknowledges the save. Closing the
dialog with the cross discards unsaved edits. Reopen the details to see the
saved values. Leaving a field empty inherits the current server-wide setting,
not the factory default. Only the fields you fill override that torrent.

**Use global settings** immediately resets all three overrides after a successful
server response. It preserves retention and the active download state. Empty
fields can also be saved normally; percentages reset to null and cache size to zero.

The limit is in MiB: `70000` means 73,400,320,000 bytes (about 68.36 GiB).
Preload is the amount buffered before playback starts; read-ahead is the share
of the ordinary cache kept ahead of the playback position. These fields do not
start a full download. **Download fully and keep** is a separate action that
retains every piece even when the torrent exceeds its ordinary cache limit.
Empty fields do not remove retention; **Return to ordinary cache** does.

## Download fully and keep

Open the torrent details and select **Download fully and keep**. Disk caching
must be enabled before starting the first retained download. Every file in the
selected torrent is downloaded, including all episodes in a series torrent.
Downloads run in the background and report progress and errors independently
of the playback/preload buffer. A torrent can be watched during download.
No additional preload or cache-fill action is needed after pressing this button.

The cache.3 implementation requests all files using the engine's file priorities.
It does not sequentially reread the retained prefix to advance a streaming reader.
Pause cancels the task and removes its file priorities without waiting for a peer
to supply a missing piece; playback readers keep their own priorities.

Retained pieces bypass cache eviction and RemoveCacheOnDrop. The original disk
path and protection are persisted separately from global settings, so shrinking
the global cache, changing its path, or switching the default to RAM does not
discard retained data. Completed downloads stay protected. Pausing stops the
background task while preserving downloaded pieces. **Return to ordinary cache**
explicitly removes protection after confirmation; subsequent reads may evict
pieces under the effective limit. Deleting the torrent remains an explicit
deletion of its saved data.

Unfinished tasks and torrent metadata are persisted and resumed on engine
startup/reconnect. Queue admission checks free space with a safety margin and
accounts for other active tasks; a running task stops on low disk space.
External writers can still fill the disk, so this is not a filesystem quota.

## API

Authenticated `POST /cache`, JSON bodies:

```json
{"action":"policy","hash":"<40-character infohash>"}
```

```json
{"action":"set_policy","hash":"<infohash>","policy":{"cache_size":2147483648,"preload":10,"read_ahead":95}}
```

`cache_size` is bytes; zero inherits. Null percentages inherit. `keep`,
`download`, and `disk_path` cannot be changed by the settings form/request.
Use explicit actions `download`, `pause`, and `release` with the same hash.
The response contains policy, task state, completed bytes, total bytes, and an
optional error. Removing protection does not itself delete files immediately.

Reset all ordinary overrides while preserving keep/download:

```json
{"action":"set_policy","hash":"<infohash>","policy":{"cache_size":0,"preload":null,"read_ahead":null}}
```

## Scope and limitations

- A retained task currently covers the entire torrent, not individual episodes.
- Protection applies to TorrServer eviction and disconnect cleanup. External
  RouterOS schedules, shell scripts, disk formatting and manual deletion can
  still delete files. Age-based external cleanup must exclude saved data.
- Default cache settings remain the fallback for torrents without overrides.
- Per-torrent settings can be changed without restarting every torrent.
- This is a custom build, not an official YouROK release; back up configuration
  and cache before testing it on a router.

## Validation

The integration test uses two loopback-only torrent clients and generated data.
It downloads a torrent fully, closes its seed, reduces the cache, reconnects the
engine with different global storage settings, and reads the saved bytes back
without a peer. Unit tests cover persistence, inheritance, zero preload,
disconnect protection, individual limits, invalid requests and UI actions.
The generated download is 8.5 MiB, exceeding both the old 4 MiB streaming window
and the 5 MiB global cache budget. A no-peer subtest verifies that pause returns,
retains protection, releases background file priorities and permits resume.

The cache.3 Linux ARM64 binary was cross-compiled on Windows with Go 1.27.1.
On hAP ax3 / RouterOS 7.25.3 it resumed an incomplete retained download and
downloaded additional data; an actual pause returned in under a second and
resume preserved the downloaded byte count and protection. This confirms
progress and pause/resume, not completion of the entire large torrent.

On hAP ax3 / RouterOS 7.25.3, a retained 21,996,469,876-byte torrent kept all
1,312 piece paths and sizes after reducing the default cache to 2 GiB and
restarting the container. Three 1 MiB HTTP range samples (start, middle, end)
had identical SHA256 digests across both operations. This was not a complete
playback or a full byte-for-byte rehash. An override of 70,000 MiB also
persisted after closing and reopening the browser dialog.

```text
go test -tags nosqlite ./settings -run TestTorrentCache
go test -tags nosqlite ./torr/storage/... ./torr ./web/api
CI=true npm test -- --watchAll=false --runInBand CachePolicy.test.jsx
npm run build
```

On Windows, an existing unrelated upstream settings test,
`TestMigrateWAFListsWriteFailureKeepsFiles`, relies on Unix-style write
permissions and fails. The focused cache-policy tests pass separately.

Before proposing this upstream, run the Linux race detector and test a large
multi-file download and low-disk conditions on the target storage device.
