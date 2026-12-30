package torr

import (
	"errors"
	"testing"

	"github.com/anacrolix/dht/v2"
)

func TestParseDHTNodes(t *testing.T) {
	addrs, err := ParseDHTNodes([]string{"192.168.2.20:51510", "[2001:db8::1]:6881"})
	if err != nil {
		t.Fatal(err)
	}
	if len(addrs) != 2 || addrs[0].String() != "192.168.2.20:51510" || addrs[1].String() != "[2001:db8::1]:6881" {
		t.Fatalf("unexpected addresses: %v", addrs)
	}
	for _, bad := range []string{"", "192.168.2.20", "192.168.2.20:0", "192.168.2.20:70000", "example.com:6881", ":6881", "0.0.0.0:6881"} {
		if _, err := ParseDHTNodes([]string{"192.168.2.20:51510", bad}); err == nil {
			t.Errorf("%q must be rejected", bad)
		}
	}
}

func TestWithExtraDHTNodes(t *testing.T) {
	extra, err := ParseDHTNodes([]string{"192.168.2.20:51510"})
	if err != nil {
		t.Fatal(err)
	}
	public, err := ParseDHTNodes([]string{"203.0.113.1:6881"})
	if err != nil {
		t.Fatal(err)
	}
	fail := errors.New("nothing resolved")
	base := func(a []dht.Addr, err error) func(string) dht.StartingNodesGetter {
		return func(string) dht.StartingNodesGetter { return func() ([]dht.Addr, error) { return a, err } }
	}

	got, err := withExtraDHTNodes(extra, base(public, nil))("udp4")()
	if err != nil || len(got) != 2 || got[0].String() != extra[0].String() || got[1].String() != public[0].String() {
		t.Fatalf("got %v, %v", got, err)
	}
	got, err = withExtraDHTNodes(extra, base(nil, fail))("udp4")()
	if err != nil || len(got) != 1 {
		t.Fatalf("extra nodes must survive a public lookup failure: %v, %v", got, err)
	}
	if _, err = withExtraDHTNodes(nil, base(nil, fail))("udp4")(); !errors.Is(err, fail) {
		t.Fatalf("lookup failure must be returned when there are no extra nodes: %v", err)
	}
}
