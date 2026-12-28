package torrent

import (
	"fmt"
	"testing"

	pp "github.com/anacrolix/torrent/peer_protocol"
)

// Filling the peer's request window must terminate piece selection. The tail
// deliberately has no chunk metadata: none is needed once the window is full.
// Previously only the inner chunk loop stopped, and the outer piece loop kept
// scanning the whole torrent under the client write lock.
func TestFullRequestWindowDoesNotReadUnusedTail(t *testing.T) {
	cn := chokeFixture(2)
	defer stopChokeFixture(cn)
	cn.PeerChoked = false
	cn.t.pieces[1].t = nil
	cn.fillWriteBuffer(func(pp.Message) bool { return true })
	if got, want := len(cn.requests), cn.nominalMaxRequests(); got != want {
		t.Fatalf("queued %d requests, want %d", got, want)
	}
}

func BenchmarkFullRequestWindow(b *testing.B) {
	for _, pieces := range []int{64, 19513} {
		for _, original := range []bool{true, false} {
			name := "fixed"
			if original {
				name = "before"
			}
			b.Run(fmt.Sprintf("%s/%d", name, pieces), func(b *testing.B) {
				for i := 0; i < b.N; i++ {
					b.StopTimer()
					cn := chokeFixture(pieces)
					cn.PeerChoked = false
					b.StartTimer()
					if original {
						cn.fillWriteBufferBeforeChokeOptimization(func(pp.Message) bool { return true })
					} else {
						cn.fillWriteBuffer(func(pp.Message) bool { return true })
					}
					b.StopTimer()
					stopChokeFixture(cn)
				}
			})
		}
	}
}
