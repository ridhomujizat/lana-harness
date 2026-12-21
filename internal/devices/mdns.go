package devices

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

const (
	mdnsServiceType = "_lana._tcp.local."
	mdnsAddr4       = "224.0.0.251:5353"
	mdnsTTL         = 120
)

// MDNSRecord describes one Lana instance found via mDNS (_lana._tcp.local.).
type MDNSRecord struct {
	ID       string
	Name     string
	Version  string
	Protocol int
	Host     string
	Port     int
	Addrs    []string
}

// MDNSAnnouncer advertises this laptop's LAN peer listener on _lana._tcp.local.
// using pure-Go UDP multicast (RFC 6762/6763, no cgo, no extra dependencies).
type MDNSAnnouncer struct {
	id      string
	name    string
	version string
	port    int
	addrs   func() []string

	mu     sync.Mutex
	conn   *net.UDPConn
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewMDNSAnnouncer constructs an announcer for this laptop.
func NewMDNSAnnouncer(id, name, version string, port int) *MDNSAnnouncer {
	return &MDNSAnnouncer{
		id:      id,
		name:    name,
		version: version,
		port:    port,
		addrs:   LocalLANAddrs,
	}
}

// Start joins 224.0.0.251:5353 and responds to _lana._tcp.local. PTR queries.
func (a *MDNSAnnouncer) Start() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.conn != nil {
		return nil
	}
	gaddr, err := net.ResolveUDPAddr("udp4", mdnsAddr4)
	if err != nil {
		return err
	}
	conn, err := net.ListenMulticastUDP("udp4", nil, gaddr)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.conn = conn
	a.cancel = cancel
	a.wg.Add(1)
	go a.serve(ctx, conn, gaddr)
	return nil
}

// Stop sends a goodbye packet (TTL 0) and closes the socket.
func (a *MDNSAnnouncer) Stop() {
	a.mu.Lock()
	conn := a.conn
	cancel := a.cancel
	a.conn = nil
	a.cancel = nil
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if conn != nil {
		if gaddr, err := net.ResolveUDPAddr("udp4", mdnsAddr4); err == nil {
			if pkt, err := a.buildResponse(0); err == nil {
				_, _ = conn.WriteToUDP(pkt, gaddr)
			}
		}
		_ = conn.Close()
	}
	a.wg.Wait()
}

func (a *MDNSAnnouncer) serve(ctx context.Context, conn *net.UDPConn, gaddr *net.UDPAddr) {
	defer a.wg.Done()
	// Announce immediately on start and once more shortly after (RFC 6762).
	if pkt, err := a.buildResponse(mdnsTTL); err == nil {
		_, _ = conn.WriteToUDP(pkt, gaddr)
	}
	buf := make([]byte, 4096)
	for {
		_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		n, _, err := conn.ReadFromUDP(buf)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return
		}
		var msg dnsmessage.Message
		if err := msg.Unpack(buf[:n]); err != nil || msg.Header.Response {
			continue
		}
		if !wantsLanaService(msg.Questions) {
			continue
		}
		if pkt, err := a.buildResponse(mdnsTTL); err == nil {
			_, _ = conn.WriteToUDP(pkt, gaddr)
		}
	}
}

func (a *MDNSAnnouncer) instanceName() string {
	return "lana-" + a.id + "." + mdnsServiceType
}

func (a *MDNSAnnouncer) hostName() string {
	return "lana-" + a.id + ".local."
}

func (a *MDNSAnnouncer) buildResponse(ttl uint32) ([]byte, error) {
	svcName, err := dnsmessage.NewName(mdnsServiceType)
	if err != nil {
		return nil, err
	}
	instName, err := dnsmessage.NewName(a.instanceName())
	if err != nil {
		return nil, err
	}
	hostName, err := dnsmessage.NewName(a.hostName())
	if err != nil {
		return nil, err
	}
	txt := []string{
		"id=" + a.id,
		"name=" + a.name,
		"v=" + a.version,
		"p=" + strconv.Itoa(ProtocolVersion),
	}
	// Build the mDNS response message.
	var msg dnsmessage.Message
	msg.Header = dnsmessage.Header{Response: true, Authoritative: true}
	msg.Answers = []dnsmessage.Resource{
		{
			Header: dnsmessage.ResourceHeader{Name: svcName, Type: dnsmessage.TypePTR, Class: dnsmessage.ClassINET, TTL: ttl},
			Body:   &dnsmessage.PTRResource{PTR: instName},
		},
		{
			Header: dnsmessage.ResourceHeader{Name: instName, Type: dnsmessage.TypeSRV, Class: dnsmessage.ClassINET, TTL: ttl},
			Body:   &dnsmessage.SRVResource{Priority: 0, Weight: 0, Port: uint16(a.port), Target: hostName},
		},
		{
			Header: dnsmessage.ResourceHeader{Name: instName, Type: dnsmessage.TypeTXT, Class: dnsmessage.ClassINET, TTL: ttl},
			Body:   &dnsmessage.TXTResource{TXT: txt},
		},
	}
	for _, s := range a.addrs() {
		ip := net.ParseIP(s).To4()
		if ip == nil {
			continue
		}
		var a4 [4]byte
		copy(a4[:], ip)
		msg.Additionals = append(msg.Additionals, dnsmessage.Resource{
			Header: dnsmessage.ResourceHeader{Name: hostName, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: ttl},
			Body:   &dnsmessage.AResource{A: a4},
		})
	}
	return msg.Pack()
}

func wantsLanaService(qs []dnsmessage.Question) bool {
	for _, q := range qs {
		name := strings.ToLower(q.Name.String())
		if name == mdnsServiceType && (q.Type == dnsmessage.TypePTR || q.Type == dnsmessage.TypeALL) {
			return true
		}
	}
	return false
}

// BrowseMDNS queries _lana._tcp.local. for timeout and returns discovered
// instances excluding selfID.
func BrowseMDNS(ctx context.Context, timeout time.Duration, selfID string) ([]MDNSRecord, error) {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	gaddr, err := net.ResolveUDPAddr("udp4", mdnsAddr4)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenMulticastUDP("udp4", nil, gaddr)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()

	query, err := buildPTRQuery()
	if err != nil {
		return nil, err
	}
	_, _ = conn.WriteToUDP(query, gaddr)

	deadline := time.Now().Add(timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	byID := map[string]*MDNSRecord{}
	buf := make([]byte, 4096)
	for {
		if ctx.Err() != nil {
			break
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			break
		}
		if rem > 250*time.Millisecond {
			rem = 250 * time.Millisecond
		}
		_ = conn.SetReadDeadline(time.Now().Add(rem))
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			break
		}
		var msg dnsmessage.Message
		if err := msg.Unpack(buf[:n]); err != nil || !msg.Header.Response {
			continue
		}
		parseMDNSMessage(msg, src.IP, selfID, byID)
	}
	out := make([]MDNSRecord, 0, len(byID))
	for _, r := range byID {
		out = append(out, *r)
	}
	return out, nil
}

func buildPTRQuery() ([]byte, error) {
	svc, err := dnsmessage.NewName(mdnsServiceType)
	if err != nil {
		return nil, err
	}
	msg := dnsmessage.Message{
		Header: dnsmessage.Header{Response: false},
		Questions: []dnsmessage.Question{
			{Name: svc, Type: dnsmessage.TypePTR, Class: dnsmessage.ClassINET},
		},
	}
	return msg.Pack()
}

func parseMDNSMessage(msg dnsmessage.Message, srcIP net.IP, selfID string, out map[string]*MDNSRecord) {
	all := make([]dnsmessage.Resource, 0, len(msg.Answers)+len(msg.Additionals))
	all = append(all, msg.Answers...)
	all = append(all, msg.Additionals...)

	type instData struct {
		port   int
		target string
		txt    map[string]string
		ttl    uint32
	}
	insts := map[string]*instData{}
	addrsByHost := map[string][]string{}

	for _, r := range all {
		name := strings.ToLower(r.Header.Name.String())
		switch body := r.Body.(type) {
		case *dnsmessage.SRVResource:
			d := insts[name]
			if d == nil {
				d = &instData{}
				insts[name] = d
			}
			d.port = int(body.Port)
			d.target = strings.ToLower(body.Target.String())
			d.ttl = r.Header.TTL
		case *dnsmessage.TXTResource:
			d := insts[name]
			if d == nil {
				d = &instData{}
				insts[name] = d
			}
			d.txt = make(map[string]string, len(body.TXT))
			for _, kv := range body.TXT {
				k, v, ok := strings.Cut(kv, "=")
				if ok {
					d.txt[k] = v
				}
			}
			if d.ttl == 0 {
				d.ttl = r.Header.TTL
			}
		case *dnsmessage.AResource:
			ip := net.IP(body.A[:]).String()
			addrsByHost[name] = append(addrsByHost[name], ip)
		case *dnsmessage.AAAAResource:
			ip := net.IP(body.AAAA[:]).String()
			addrsByHost[name] = append(addrsByHost[name], ip)
		}
	}

	for _, d := range insts {
		id := d.txt["id"]
		if id == "" || id == selfID || d.port <= 0 {
			continue
		}
		if d.ttl == 0 {
			delete(out, id)
			continue
		}
		rec := out[id]
		if rec == nil {
			rec = &MDNSRecord{ID: id}
			out[id] = rec
		}
		if d.txt["name"] != "" {
			rec.Name = d.txt["name"]
		}
		if d.txt["v"] != "" {
			rec.Version = d.txt["v"]
		}
		if p, err := strconv.Atoi(d.txt["p"]); err == nil {
			rec.Protocol = p
		}
		rec.Host = strings.TrimSuffix(d.target, ".")
		rec.Port = d.port
		addrs := dedupStrings(addrsByHost[d.target])
		if len(addrs) == 0 && srcIP != nil && !srcIP.IsUnspecified() {
			addrs = []string{srcIP.String()}
		}
		rec.Addrs = dedupStrings(append(rec.Addrs, addrs...))
	}
}

// LocalLANAddrs returns this machine's non-loopback private/LAN IPv4 addresses.
func LocalLANAddrs() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		// Skip Tailscale utun/tailscale0 interfaces (100.64.0.0/10).
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipNet.IP.To4()
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				continue
			}
			if isCGNAT(ip) {
				continue
			}
			out = append(out, ip.String())
		}
	}
	return dedupStrings(out)
}

func isCGNAT(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	return ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127
}

// FormatLANAddr joins ip and port for dialing.
func FormatLANAddr(ip string, port int) string {
	return net.JoinHostPort(ip, strconv.Itoa(port))
}

// ParseLANAddr validates a "host:port" address.
func ParseLANAddr(addr string) (string, int, error) {
	h, p, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return "", 0, fmt.Errorf("invalid lan address %q: %w", addr, err)
	}
	port, err := strconv.Atoi(p)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("invalid lan port %q", p)
	}
	return h, port, nil
}
