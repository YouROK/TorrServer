package torrstor

import (
	"bytes"
	"crypto/sha1"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"server/torr/storage/manualcache"
)

func openManualPieceTest(t *testing.T, data []byte) (*Cache, *manualcache.Store, metainfo.Hash, string) {
	t.Helper()
	initTestSettings(t)
	length := int64(len(data))
	sum := sha1.Sum(data)
	info := &metainfo.Info{Name: "test", PieceLength: length, Length: length, Pieces: sum[:]}
	hash := metainfo.HashBytes(data)
	manualPath := t.TempDir()
	manual, err := manualcache.Open(manualPath, length)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manual.Close() })
	storage := NewStorage(length)
	storage.SetManualStore(manual)
	impl, err := storage.OpenTorrent(info, hash)
	if err != nil {
		t.Fatal(err)
	}
	c := impl.(*Cache)
	t.Cleanup(func() { _ = c.Close() })
	return c, manual, hash, manualPath
}

func TestManualPieceStorageSharesCompletedBytesWithClient(t *testing.T) {
	data := []byte("manual cache bytes")
	c, store, hash, _ := openManualPieceTest(t, data)
	d, err := store.Begin(hash, map[int]int64{0: int64(len(data))})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.BeginManualPiece(0, d); err != nil {
		t.Fatal(err)
	}
	p := c.getPieces()[0]
	if _, err := p.WriteAt(data, 0); err != nil {
		t.Fatal(err)
	}
	verifyPieceBytes(t, p, data) // native hashing can read the stage
	if p.Completion().Complete {
		t.Fatal("an unverified stage was reported available to peers")
	}
	if err := p.MarkComplete(); err != nil {
		t.Fatal(err)
	}
	if err := c.EndManualPiece(0); err != nil {
		t.Fatal(err)
	}
	if err := d.End(); err != nil {
		t.Fatal(err)
	}
	p.Release() // evict only the regular backing
	if p.Size != 0 || !p.Completion().Complete {
		t.Fatalf("regular fill=%d and native completion=%v", p.Size, p.Completion())
	}
	verifyPieceBytes(t, p, data)
	if err := store.Clear(hash); err != nil {
		t.Fatal(err)
	}
	if p.Completion().Complete {
		t.Fatal("the cleared manual piece still claims to be available")
	}
}

func TestManualPieceCopiesVerifiedRegularData(t *testing.T) {
	data := []byte("preexisting bytes")
	for _, split := range []int{len(data), len(data) / 2} {
		c, store, hash, _ := openManualPieceTest(t, data)
		p := c.getPieces()[0]
		if _, err := p.WriteAt(data[:split], 0); err != nil {
			t.Fatal(err)
		}
		if split == len(data) {
			if err := p.MarkComplete(); err != nil {
				t.Fatal(err)
			}
		}
		d, err := store.Begin(hash, map[int]int64{0: int64(len(data))})
		if err != nil {
			t.Fatal(err)
		}
		if err := c.BeginManualPiece(0, d); err != nil {
			t.Fatal(err)
		}
		if split < len(data) {
			if _, err := p.WriteAt(data[split:], int64(split)); err != nil {
				t.Fatal(err)
			}
			verifyPieceBytes(t, p, data)
			if err := p.MarkComplete(); err != nil {
				t.Fatal(err)
			}
		}
		if err := d.End(); err != nil {
			t.Fatal(err)
		}
		if !store.Has(hash, 0, int64(len(data))) || p.Size != int64(len(data)) {
			t.Fatalf("expected both backing stores to hold %d bytes", len(data))
		}
		if err := store.Clear(hash); err != nil {
			t.Fatal(err)
		}
		if !p.Completion().Complete {
			t.Fatal("clearing the manual copy invalidated the regular copy")
		}
		verifyPieceBytes(t, p, data)
	}
}

func TestManualHashFailureInvalidatesDiskCopy(t *testing.T) {
	data := []byte("correct bytes")
	corrupt := bytes.Repeat([]byte("x"), len(data))
	for _, test := range []struct {
		name    string
		regular bool
	}{
		{name: "manual backing only"},
		{name: "independent regular copy", regular: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			c, store, hash, manualPath := openManualPieceTest(t, data)
			p := c.getPieces()[0]
			writeVerified := func() {
				if _, err := p.WriteAt(data, 0); err != nil {
					t.Fatal(err)
				}
				if err := p.MarkComplete(); err != nil {
					t.Fatal(err)
				}
			}
			if test.regular {
				writeVerified()
			}
			d, err := store.Begin(hash, map[int]int64{0: int64(len(data))})
			if err != nil {
				t.Fatal(err)
			}
			if err := c.BeginManualPiece(0, d); err != nil {
				t.Fatal(err)
			}
			if !test.regular {
				writeVerified()
			}
			if err := d.End(); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(manualPath, "pieces-v1", hash.HexString()+"-0.piece")
			if err := os.WriteFile(path, corrupt, 0o600); err != nil {
				t.Fatal(err)
			}
			verifyPieceBytes(t, p, corrupt) // same length, but native hash verification will fail
			if err := p.MarkNotComplete(); err != nil {
				t.Fatal(err)
			}
			if store.Has(hash, 0, int64(len(data))) || p.Completion().Complete != test.regular {
				t.Fatalf("manual fill=%d and native completion=%v", store.CachedBytes(hash), p.Completion())
			}
			if test.regular {
				verifyPieceBytes(t, p, data)
			}
		})
	}
}

func TestCancelManualPiecePreservesOnlyReceivedBlocks(t *testing.T) {
	data := []byte("block1block2block3")
	c, store, hash, _ := openManualPieceTest(t, data)
	d, err := store.Begin(hash, map[int]int64{0: int64(len(data))})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.BeginManualPiece(0, d); err != nil {
		t.Fatal(err)
	}
	p := c.getPieces()[0]
	if _, err := p.WriteAt(data[:6], 0); err != nil {
		t.Fatal(err)
	}
	if _, err := p.WriteAt(data[12:], 12); err != nil {
		t.Fatal(err)
	}
	if err := c.EndManualPiece(0); err != nil {
		t.Fatal(err)
	}
	if err := d.End(); err != nil {
		t.Fatal(err)
	}
	if p.Size != 12 || p.Completion().Complete || store.CachedBytes(hash) != 0 {
		t.Fatalf("regular fill=%d native completion=%v manual fill=%d", p.Size, p.Completion(), store.CachedBytes(hash))
	}
	if _, err := p.WriteAt(data[6:12], 6); err != nil {
		t.Fatal(err)
	}
	verifyPieceBytes(t, p, data)
}

type rejectingManualWriter struct{ storage.PieceImpl }

func (rejectingManualWriter) WriteAt([]byte, int64) (int, error) {
	return 0, errors.New("manual disk write failed")
}

func TestFailedManualWriteRetainsNativePieceData(t *testing.T) {
	data := []byte("block1block2")
	c, store, hash, _ := openManualPieceTest(t, data)
	d, err := store.Begin(hash, map[int]int64{0: int64(len(data))})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.BeginManualPiece(0, d); err != nil {
		t.Fatal(err)
	}
	p := c.getPieces()[0]
	if _, err := p.WriteAt(data[:6], 0); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	p.manual.target = rejectingManualWriter{p.manual.target}
	p.mu.Unlock()
	if n, err := p.WriteAt(data[6:], 6); n != 6 || err != nil {
		t.Fatalf("fallback wrote %d bytes: %v", n, err)
	}
	if err := d.End(); err != nil {
		t.Fatal(err)
	}
	verifyPieceBytes(t, p, data)
}

func verifyPieceBytes(t *testing.T, piece *Piece, want []byte) {
	t.Helper()
	data := make([]byte, len(want))
	n, err := piece.ReadAt(data, 0)
	if err != nil || n != len(data) || !bytes.Equal(data, want) {
		t.Fatalf("read %d bytes %q with error %v, want %q", n, data, err, want)
	}
}
