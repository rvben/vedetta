package mqtt

import (
	"fmt"
	"net"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/grandcat/zeroconf"
)

// A scan stays on the loopback interface here, so it asks nothing of the
// network the tests run in.
func TestDiscoverBrokersFinishes(t *testing.T) {
	interfaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	var loopback []net.Interface
	for _, i := range interfaces {
		if i.Flags&net.FlagLoopback != 0 && i.Flags&net.FlagMulticast != 0 {
			loopback = append(loopback, i)
		}
	}
	if len(loopback) == 0 {
		t.Skip("the loopback interface has no multicast")
	}
	// Another run of this test on the same machine is heard as well.
	want := Broker{Name: fmt.Sprintf("broker-%d", os.Getpid()), Host: "192.0.2.5", Port: 1884}
	server, err := zeroconf.RegisterProxy(want.Name, "_mqtt._tcp", "local.", 1884, "broker", []string{"192.0.2.5"}, nil, loopback)
	if err != nil {
		t.Skipf("cannot announce a broker on the loopback interface: %v", err)
	}
	defer server.Shutdown()

	for range 3 {
		brokers, err := discoverBrokers(500*time.Millisecond, zeroconf.SelectIfaces(loopback))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(brokers, want) {
			t.Fatalf("found %+v, want %+v", brokers, want)
		}
	}
	// The resolver finishes in goroutines of its own.
	time.Sleep(100 * time.Millisecond)
}
