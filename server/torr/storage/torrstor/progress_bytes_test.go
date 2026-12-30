package torrstor

import "testing"

func TestFilledBytesDoesNotNeedTorrentPriorityState(t *testing.T) {
	// Restored disk pieces can exist before SetTorrent. A byte-only progress
	// sample must work without invoking PieceState on the torrent client.
	c := NewCache(1024, nil)
	c.pieces[0] = &Piece{Id: 0, Size: 1024}
	c.pieces[1] = &Piece{Id: 1, Size: 17}
	c.pieces[2] = &Piece{Id: 2}
	if got := c.FilledBytes(); got != 1041 {
		t.Fatalf("stored bytes = %d, want 1041", got)
	}
	c.pieces = nil
	if got := c.FilledBytes(); got != 0 {
		t.Fatalf("closed cache reports %d bytes", got)
	}
}
