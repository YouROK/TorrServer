package settings

import (
	"encoding/json"

	"server/log"
)

type Viewed struct {
	Hash      string  `json:"hash"`
	FileIndex int     `json:"file_index"`
	TimeCode  float64 `json:"timecode"`
	Duration  float64 `json:"duration,omitempty"`
}

func readIndexes(buf []byte) map[int]float64 {
	m := map[int]float64{}
	if json.Unmarshal(buf, &m) == nil {
		return m
	}
	var old map[int]struct{}
	if json.Unmarshal(buf, &old) == nil {
		for k := range old {
			m[k] = 0
		}
	}
	return m
}

func SetViewed(vv *Viewed) {
	val := vv.TimeCode
	if BTsets == nil || !BTsets.TrackTimecode {
		val = 0
	}

	m := readIndexes(tdb.Get("Viewed", vv.Hash))
	m[vv.FileIndex] = val
	buf, err := json.Marshal(m)
	if err == nil {
		tdb.Set("Viewed", vv.Hash, buf)
	} else {
		log.TLogln("Error set viewed:", err)
	}

	// Duration has the same "index: seconds" format, under its own key.
	// A request without duration keeps the stored value, except on reset (timecode 0).
	d := readIndexes(tdb.Get("Duration", vv.Hash))
	if vv.Duration > 0 {
		d[vv.FileIndex] = vv.Duration
	} else if _, ok := d[vv.FileIndex]; ok && vv.TimeCode == 0 {
		delete(d, vv.FileIndex)
	} else {
		return
	}
	if buf, err := json.Marshal(d); err == nil {
		tdb.Set("Duration", vv.Hash, buf)
	}
}

func RemViewed(vv *Viewed) {
	buf := tdb.Get("Viewed", vv.Hash)
	m := readIndexes(buf)
	if vv.FileIndex != -1 {
		delete(m, vv.FileIndex)
		buf, err := json.Marshal(m)
		if err == nil {
			tdb.Set("Viewed", vv.Hash, buf)
		}
	} else {
		tdb.Rem("Viewed", vv.Hash)
		tdb.Rem("Duration", vv.Hash)
	}
}

func ListViewed(hash string) []*Viewed {
	if hash != "" {
		buf := tdb.Get("Viewed", hash)
		if len(buf) == 0 {
			return []*Viewed{}
		}
		m := readIndexes(buf)
		d := readIndexes(tdb.Get("Duration", hash))
		var ret []*Viewed
		for i, tc := range m {
			ret = append(ret, &Viewed{Hash: hash, FileIndex: i, TimeCode: tc, Duration: d[i]})
		}
		return ret
	} else {
		var ret []*Viewed
		keys := tdb.List("Viewed")
		for _, key := range keys {
			buf := tdb.Get("Viewed", key)
			if len(buf) == 0 {
				continue
			}
			m := readIndexes(buf)
			d := readIndexes(tdb.Get("Duration", key))
			for i, tc := range m {
				ret = append(ret, &Viewed{Hash: key, FileIndex: i, TimeCode: tc, Duration: d[i]})
			}
		}
		return ret
	}
}
