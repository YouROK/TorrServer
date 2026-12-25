package settings

import (
	"encoding/binary"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	bolt "go.etcd.io/bbolt"
)

func testMetainfoDB(t *testing.T) *bolt.DB {
	db, err := bolt.Open(filepath.Join(t.TempDir(), "config.db"), 0o666, &bolt.Options{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	old := globalBboltDB
	globalBboltDB = &TDB{db: db}
	t.Cleanup(func() {
		globalBboltDB = old
		db.Close()
	})
	return db
}

func testInfo(i int) ([]byte, metainfo.Hash) {
	info := []byte(fmt.Sprintf("d4:name%d:%de", len(fmt.Sprint(i)), i))
	return info, metainfo.HashBytes(info)
}

func TestMetainfoRoundTrip(t *testing.T) {
	testMetainfoDB(t)
	info, hash := testInfo(1)
	if got := GetMetainfo(hash); got != nil {
		t.Fatalf("empty cache returned %q", got)
	}
	SetMetainfo(hash, info)
	if got := GetMetainfo(hash); string(got) != string(info) {
		t.Fatalf("got %q, want %q", got, info)
	}
	RemMetainfo(hash)
	if got := GetMetainfo(hash); got != nil {
		t.Fatalf("removed entry returned %q", got)
	}
}

func TestMetainfoWrongInfoIgnored(t *testing.T) {
	testMetainfoDB(t)
	info, _ := testInfo(1)
	_, other := testInfo(2)
	SetMetainfo(other, info)
	if got := GetMetainfo(other); got != nil {
		t.Fatalf("info with another hash returned %q", got)
	}
}

func TestMetainfoReadOnly(t *testing.T) {
	testMetainfoDB(t)
	ReadOnly = true
	defer func() { ReadOnly = false }()
	info, hash := testInfo(1)
	SetMetainfo(hash, info)
	if got := GetMetainfo(hash); got != nil {
		t.Fatalf("read-only mode stored %q", got)
	}
}

func TestMetainfoTrimOldest(t *testing.T) {
	db := testMetainfoDB(t)
	max := MetainfoCacheMax
	// entries with increasing times, the first ones are the oldest
	err := db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists([]byte(metainfoBucket))
		if err != nil {
			return err
		}
		for i := 0; i < max; i++ {
			info, hash := testInfo(i)
			val := make([]byte, 8+len(info))
			binary.BigEndian.PutUint64(val, uint64(1000+i))
			copy(val[8:], info)
			if err := b.Put(hash[:], val); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	info, hash := testInfo(max)
	SetMetainfo(hash, info)

	if got := GetMetainfo(hash); got == nil {
		t.Fatal("new entry was trimmed")
	}
	if _, oldest := testInfo(0); GetMetainfo(oldest) != nil {
		t.Fatal("oldest entry was kept")
	}
	if _, second := testInfo(1); GetMetainfo(second) == nil {
		t.Fatal("second oldest entry was trimmed")
	}
	db.View(func(tx *bolt.Tx) error {
		n := 0
		tx.Bucket([]byte(metainfoBucket)).ForEach(func(_, _ []byte) error { n++; return nil })
		if n != max {
			t.Fatalf("%d entries, want %d", n, max)
		}
		return nil
	})
}
