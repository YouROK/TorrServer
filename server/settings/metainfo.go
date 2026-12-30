package settings

import (
	"encoding/binary"
	"sort"
	"time"

	"server/log"

	"github.com/anacrolix/torrent/metainfo"
	bolt "go.etcd.io/bbolt"
)

// Info dictionaries of opened torrents, so a torrent opened again does not have
// to fetch them from peers. Torrents saved to the list keep their info in
// "Torrents" already; this bucket is for everything else.
// It goes straight to bbolt, past DBReadCache, so the cache does not sit in memory.

const (
	metainfoBucket = "Metainfo"
	// newest entries kept; older ones are removed when a new one is stored
	MetainfoCacheMax = 500
)

func metainfoDB() *bolt.DB {
	if tdb, ok := globalBboltDB.(*TDB); ok && tdb != nil {
		return tdb.db
	}
	return nil
}

// GetMetainfo returns the cached info dictionary for hash, or nil.
func GetMetainfo(hash metainfo.Hash) []byte {
	db := metainfoDB()
	if db == nil {
		return nil
	}
	var info []byte
	db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(metainfoBucket))
		if b == nil {
			return nil
		}
		v := b.Get(hash[:])
		if len(v) > 8 {
			info = make([]byte, len(v)-8)
			copy(info, v[8:])
		}
		return nil
	})
	// a damaged entry would make the torrent fail to add, so check it is the right info
	if info != nil && metainfo.HashBytes(info) != hash {
		log.TLogln("metainfo cache: wrong info for", hash.HexString())
		RemMetainfo(hash)
		return nil
	}
	return info
}

// SetMetainfo stores the info dictionary for hash (or refreshes its time) and
// drops the oldest entries over MetainfoCacheMax.
func SetMetainfo(hash metainfo.Hash, info []byte) {
	db := metainfoDB()
	if db == nil || ReadOnly || len(info) == 0 {
		return
	}
	val := make([]byte, 8+len(info))
	binary.BigEndian.PutUint64(val, uint64(time.Now().Unix()))
	copy(val[8:], info)
	err := db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists([]byte(metainfoBucket))
		if err != nil {
			return err
		}
		if err = b.Put(hash[:], val); err != nil {
			return err
		}
		return trimMetainfo(b, MetainfoCacheMax)
	})
	if err != nil {
		log.TLogln("metainfo cache: error saving", hash.HexString(), err)
	}
}

// RemMetainfo removes the cached info dictionary for hash.
func RemMetainfo(hash metainfo.Hash) {
	db := metainfoDB()
	if db == nil || ReadOnly {
		return
	}
	db.Update(func(tx *bolt.Tx) error {
		if b := tx.Bucket([]byte(metainfoBucket)); b != nil {
			return b.Delete(hash[:])
		}
		return nil
	})
}

func trimMetainfo(b *bolt.Bucket, max int) error {
	type entry struct {
		key []byte
		ts  uint64
	}
	var list []entry
	b.ForEach(func(k, v []byte) error {
		var ts uint64
		if len(v) >= 8 {
			ts = binary.BigEndian.Uint64(v)
		}
		list = append(list, entry{append([]byte(nil), k...), ts})
		return nil
	})
	if len(list) <= max {
		return nil
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ts < list[j].ts })
	for _, e := range list[:len(list)-max] {
		if err := b.Delete(e.key); err != nil {
			return err
		}
	}
	return nil
}
