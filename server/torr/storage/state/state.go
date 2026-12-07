package state

import (
	"server/torr/state"
)

type CacheState struct {
	Hash            string
	Capacity        int64
	Filled          int64
	PiecesLength    int64
	PiecesCount     int
	Torrent         *state.TorrentStatus
	Pieces          map[int]ItemState
	Readers         []*ReaderState
	ManualCache     *ManualCacheStatus `json:"ManualCache,omitempty"`
	ManualPieces    map[int]bool       `json:"ManualPieces,omitempty"`
	ManualFileBytes map[int]int64      `json:"ManualFileBytes,omitempty"`
}

type ManualCacheStatus struct {
	Capacity     int64       `json:"Capacity"`
	Used         int64       `json:"Used"`
	Evicted      int64       `json:"Evicted"`
	Running      bool        `json:"Running"`
	RunningIndex *int        `json:"RunningIndex,omitempty"`
	Queued       map[int]int `json:"Queued,omitempty"`
	Cached       int64       `json:"Cached"`
	Loaded       int64       `json:"Loaded"`
	Target       int64       `json:"Target"`
	Error        string      `json:"Error,omitempty"`
}

type ItemState struct {
	Id        int
	Length    int64
	Size      int64
	Completed bool
	Priority  int
}

type ReaderState struct {
	Start  int
	End    int
	Reader int
}
