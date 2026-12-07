package manualcache

import (
	"bytes"
	"crypto/sha1"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

func TestTorrentClientPublishesVerifiedPlan(t *testing.T) {
	const pieceLength = 32 << 10
	first := bytes.Repeat([]byte{0x11}, pieceLength)
	second := bytes.Repeat([]byte{0x22}, pieceLength)
	firstSum, secondSum := sha1.Sum(first), sha1.Sum(second)
	info := metainfo.Info{
		Name: "seed.bin", Length: 2 * pieceLength, PieceLength: pieceLength,
		Pieces: append(firstSum[:], secondSum[:]...),
	}
	mi := &metainfo.MetaInfo{InfoBytes: bencode.MustMarshal(info)}
	seedStore := openTestStore(t, t.TempDir(), 2*pieceLength)
	seedData, err := seedStore.Begin(mi.HashInfoBytes(), map[int]int64{0: pieceLength, 1: pieceLength})
	if err != nil {
		t.Fatal(err)
	}
	publishTestPiece(t, seedData, 0, string(first))
	publishTestPiece(t, seedData, 1, string(second))
	seedCfg := localTorrentConfig()
	seedCfg.Seed = true
	seedCfg.DefaultStorage = seedData
	seeder, err := torrent.NewClient(seedCfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(seeder.Close)
	seed, err := seeder.AddTorrent(mi)
	if err != nil {
		t.Fatal(err)
	}
	waitForPiece(t, seed, 0)

	s := openTestStore(t, t.TempDir(), pieceLength)
	d, err := s.Begin(mi.HashInfoBytes(), map[int]int64{0: pieceLength})
	if err != nil {
		t.Fatal(err)
	}
	downCfg := localTorrentConfig()
	downCfg.DefaultStorage = d
	downloader, err := torrent.NewClient(downCfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(downloader.Close)
	target, err := downloader.AddTorrent(mi)
	if err != nil {
		t.Fatal(err)
	}
	target.AddClientPeer(seeder)
	target.Piece(0).SetPriority(torrent.PiecePriorityNow)
	waitForPiece(t, target, 0)

	got := make([]byte, pieceLength)
	if n, err := s.ReadAt(mi.HashInfoBytes(), 0, got, 0); err != nil || n != len(first) || !bytes.Equal(first, got) {
		t.Fatalf("read verified piece: %d bytes, %v", n, err)
	}
	if got := s.CachedBytes(mi.HashInfoBytes()); got != pieceLength {
		t.Fatalf("manual cache contains %d bytes instead of one piece", got)
	}
}

func localTorrentConfig() *torrent.ClientConfig {
	cfg := torrent.NewDefaultClientConfig()
	cfg.ListenHost = func(string) string { return "127.0.0.1" }
	cfg.ListenPort = 0
	cfg.NoDHT = true
	cfg.DisableUTP = true
	cfg.DisableIPv6 = true
	cfg.DisableTrackers = true
	cfg.NoDefaultPortForwarding = true
	return cfg
}

func waitForPiece(t *testing.T, tor *torrent.Torrent, piece int) {
	t.Helper()
	changes := tor.SubscribePieceStateChanges()
	defer changes.Close()
	timeout := time.NewTimer(10 * time.Second)
	defer timeout.Stop()
	for !tor.PieceState(piece).Complete {
		select {
		case <-changes.Values:
		case <-timeout.C:
			t.Fatalf("torrent did not complete piece %d", piece)
		}
	}
}
