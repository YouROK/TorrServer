package torr

import (
	"fmt"
	"log"
	"net"
	"net/netip"

	"github.com/anacrolix/dht/v2"
	"github.com/anacrolix/torrent"
)

// ParseDHTNodes validates user-supplied DHT nodes given as IP:PORT.
func ParseDHTNodes(nodes []string) ([]dht.Addr, error) {
	addrs := make([]dht.Addr, 0, len(nodes))
	for _, node := range nodes {
		ap, err := netip.ParseAddrPort(node)
		if err != nil || ap.Port() == 0 || ap.Addr().IsUnspecified() {
			return nil, fmt.Errorf("invalid DHT node %q: expected IP:PORT, for example 192.168.1.10:51413", node)
		}
		addrs = append(addrs, dht.NewAddr(net.UDPAddrFromAddrPort(ap)))
	}
	return addrs, nil
}

// withExtraDHTNodes puts extra nodes in front of the starting nodes returned by base.
func withExtraDHTNodes(extra []dht.Addr, base func(network string) dht.StartingNodesGetter) func(network string) dht.StartingNodesGetter {
	return func(network string) dht.StartingNodesGetter {
		get := base(network)
		return func() ([]dht.Addr, error) {
			addrs, err := get()
			if err != nil {
				if len(extra) == 0 {
					return nil, err
				}
				log.Println("DHT: public starting nodes are unavailable, using only --dhtnode addresses:", err)
			}
			return append(append(make([]dht.Addr, 0, len(extra)+len(addrs)), extra...), addrs...), nil
		}
	}
}

// maintainDHT keeps the routing tables populated until the client is closed. The torrent client
// itself bootstraps DHT only once, so a poor first attempt would leave it without nodes for good.
func maintainDHT(client *torrent.Client) {
	for _, s := range client.DhtServers() {
		w, ok := s.(torrent.AnacrolixDhtServerWrapper)
		if !ok {
			log.Printf("DHT: cannot maintain the routing table of unexpected server type %T", s)
			continue
		}
		go w.TableMaintainer()
	}
}
