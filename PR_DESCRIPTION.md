# Add per-torrent cache overrides and retained full downloads

A user may want to stream a small movie with a short startup buffer while a
large movie downloads fully in the background. Today cache size, preload and
read-ahead percentages are global; reducing the cache later can evict parts of
an already downloaded movie.

This change adds an optional per-infohash cache policy and an authenticated
full-download action, exposed in the torrent details dialog. Ordinary torrents
continue to inherit the existing defaults unless an override is set.

The full-download action pins pieces on disk, independently of the streaming
cache limit and RemoveCacheOnDrop. Pause preserves the partial download;
an explicit release action returns it to ordinary eviction. Disk paths and
protection survive global settings changes. Unfinished tasks resume after
engine startup/reconnect. Completed torrents are kept without restarting the
task on every reconnect. Free-space checks protect queue admission, and a
monitor stops work on low space. Persistence is verified against the backend
before protection is acknowledged.

The first implementation downloads all files in a torrent. Selecting specific
episodes/files, bandwidth scheduling and dedicated retention quotas could be
separate follow-ups. External filesystem cleanup is outside this protection.

Validation performed locally on Windows (cache.2 ARM64 build: Go 1.25.7):

- Cache-policy settings tests, including failed persistence and zero preload.
- Storage, torrent engine and authenticated API tests.
- Loopback-only integration test: download generated data, close the seed,
  reduce cache, reconnect with changed global storage settings, and read all
  bytes back without peers.
- UI tests for individual overrides, download and pause; focused ESLint.
- Production web build and cross-compilation for Linux ARM64.
- hAP ax3 / RouterOS 7.25.3: retained a 21,996,469,876-byte torrent,
  reduced the default cache to 2 GiB, restarted the container, and verified
  the same 1,312 piece paths/sizes plus three 1 MiB HTTP range checksums.
  Restored the original global settings and confirmed retention persisted.
- Manual browser check: saved a 70,000 MiB override and reopened the dialog
  to confirm persistence. Added a contrasting save button, explicit save
  instructions and a success message to avoid a disabled-looking control.

An unrelated existing Windows test for Unix write permissions,
`TestMigrateWAFListsWriteFailureKeepsFiles`, fails in the full settings suite;
the new settings tests pass separately. Linux race-detector validation and
large multi-file/low-disk testing on target hardware remain necessary before
merging. This branch does not replace an official release.

See `PER_TORRENT_CACHE.md` for behavior and the `/cache` API additions.
