package alpaca

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"strconv"

	"golang.org/x/net/ipv6"
)

const discoveryMessage = "alpacadiscovery1"

var discoveryGroup = net.ParseIP("ff12::a1:9aca")

// Discovery answers Alpaca discovery requests.
type Discovery struct {
	conns []net.PacketConn
}

// StartDiscovery answers discovery requests on a UDP port, telling clients to
// use alpacaPort. If localOnly is set, it ignores other computers. IPv6 is
// optional, so only a failure to use IPv4 is an error.
func StartDiscovery(port, alpacaPort int, localOnly bool) (*Discovery, error) {
	d := &Discovery{}
	answer := fmt.Appendf(nil, `{"AlpacaPort":%d}`, alpacaPort)
	lc := net.ListenConfig{Control: sharePort}

	c4, err := lc.ListenPacket(context.Background(), "udp4", ":"+strconv.Itoa(port))
	if err != nil {
		return nil, err
	}
	d.serve(c4, answer, localOnly)

	c6, err := lc.ListenPacket(context.Background(), "udp6", "[::]:"+strconv.Itoa(port))
	if err != nil {
		log.Printf("no discovery over IPv6: %v", err)
		return d, nil
	}
	if !joinGroup(c6) {
		log.Print("no discovery over IPv6: no network interface supports it")
		c6.Close()
		return d, nil
	}
	d.serve(c6, answer, localOnly)
	return d, nil
}

// joinGroup joins the discovery group on every interface that allows it.
func joinGroup(c net.PacketConn) bool {
	interfaces, err := net.Interfaces()
	if err != nil {
		return false
	}
	p := ipv6.NewPacketConn(c)
	joined := false
	for _, i := range interfaces {
		if i.Flags&net.FlagUp != 0 && i.Flags&net.FlagMulticast != 0 &&
			p.JoinGroup(&i, &net.UDPAddr{IP: discoveryGroup}) == nil {
			joined = true
		}
	}
	return joined
}

func (d *Discovery) serve(c net.PacketConn, answer []byte, localOnly bool) {
	d.conns = append(d.conns, c)
	go func() {
		buf := make([]byte, 1024)
		for {
			n, from, err := c.ReadFrom(buf)
			if errors.Is(err, net.ErrClosed) {
				return
			}
			// Windows reports here that an earlier answer was refused.
			if err != nil || !bytes.HasPrefix(buf[:n], []byte(discoveryMessage)) {
				continue
			}
			if addr, ok := from.(*net.UDPAddr); localOnly && !(ok && addr.IP.IsLoopback()) {
				continue
			}
			if _, err := c.WriteTo(answer, from); err != nil {
				log.Printf("cannot answer discovery request: %v", err)
			}
		}
	}()
}

// Close stops answering.
func (d *Discovery) Close() {
	for _, c := range d.conns {
		c.Close()
	}
}
