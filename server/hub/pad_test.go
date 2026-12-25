package hub

import (
	"bytes"
	"log/slog"
	"math/rand"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"xpadlink/proto"
	"xpadlink/vpad"
)

const phone uint32 = 0xCAFE0001

var bye = []byte{proto.Magic, proto.TypeBye}

type sentPkt struct {
	to  Peer
	pkt []byte
}

// relayHub is a hub with recorded pads and rumble packets.
type relayHub struct {
	*Hub
	t     *testing.T
	pads  []*rumblePad
	names []string
	mu    sync.Mutex
	sent  []sentPkt
}

func newRelayHub(t *testing.T, max int) *relayHub {
	r := &relayHub{t: t}
	r.Hub = New(Config{
		Token: "secret", MaxPads: max, Timeout: time.Second,
		New: func(name string) (vpad.Pad, error) {
			p := &rumblePad{}
			r.pads, r.names = append(r.pads, p), append(r.names, name)
			return p, nil
		},
		Send: func(to Peer, b []byte) {
			r.mu.Lock()
			r.sent = append(r.sent, sentPkt{to, b})
			r.mu.Unlock()
		},
	})
	return r
}

// send wraps inner and returns the unwrapped reply, checking its envelope.
func (r *relayHub) send(client uint32, pad byte, inner []byte, from Peer, now time.Time) []byte {
	r.t.Helper()
	b := r.Handle(proto.MarshalPad(pad, client, inner), from, now)
	if b == nil {
		return nil
	}
	v, p, c, in, err := proto.ParsePad(b)
	if err != nil || v != proto.Version || p != pad || c != client {
		r.t.Fatalf("bad reply envelope: % x", b)
	}
	return in
}

func (r *relayHub) join(client uint32, pad byte, from Peer, now time.Time, slot byte) {
	r.t.Helper()
	if b := r.send(client, pad, proto.MarshalHello("secret", "ctl"), from, now); !bytes.Equal(b, proto.MarshalAck(slot)) {
		r.t.Fatalf("pad %d: got % x, want ack for slot %d", pad, b, slot)
	}
}

func (r *relayHub) state(pad byte, seq uint16, lx int16, from Peer, now time.Time) []byte {
	r.t.Helper()
	return r.send(phone, pad, proto.State{Seq: seq, LX: lx}.Marshal(), from, now)
}

func (f *fakePad) lastLX() int16 {
	if len(f.updates) == 0 {
		return 0
	}
	return f.updates[len(f.updates)-1].LX
}

func at(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }

func TestPadVersionMismatch(t *testing.T) {
	r := newRelayHub(t, 4)
	pkt := proto.MarshalPad(3, phone, proto.MarshalHello("secret", "x"))
	pkt[2] = 3
	want := proto.MarshalPad(3, phone, proto.MarshalReject(proto.RejectVersion))
	if b := r.Handle(pkt, addrA, t0); !bytes.Equal(b, want) || r.Len() != 0 {
		t.Fatalf("got % x, want % x", b, want)
	}
}

func TestPadIgnoresGarbage(t *testing.T) {
	r := newRelayHub(t, 4)
	hello := proto.MarshalHello("secret", "x")
	r.join(phone, 0, addrA, t0, 0)
	for name, pkt := range map[string][]byte{
		"short header": proto.MarshalPad(1, phone, nil)[:5],
		"no inner":     proto.MarshalPad(1, phone, nil),
		"inner magic":  proto.MarshalPad(1, phone, []byte{0, proto.TypeHello, 0}),
		"nested":       proto.MarshalPad(1, phone, proto.MarshalPad(1, phone, hello)),
		"discover":     proto.MarshalPad(1, phone, proto.MarshalDiscover()),
		"motion":       proto.MarshalPad(0, phone, proto.Motion{Seq: 1}.Marshal()),
		"pad 16":       proto.MarshalPad(16, phone, hello),
		"pad 254":      proto.MarshalPad(254, phone, hello),
		"probe state":  proto.MarshalPad(proto.PadProbe, phone, proto.State{}.Marshal()),
		"bad state":    proto.MarshalPad(0, phone, []byte{proto.Magic, proto.TypeState, 1}),
	} {
		if b := r.Handle(pkt, addrA, t0); b != nil || r.Len() != 1 {
			t.Errorf("%s: reply % x, %d sessions", name, b, r.Len())
		}
	}
}

func TestPadBadTokenAndProbe(t *testing.T) {
	r := newRelayHub(t, 4)
	for _, pad := range []byte{0, proto.PadProbe} {
		b := r.send(phone, pad, proto.MarshalHello("wrong", "x"), addrA, t0)
		if !bytes.Equal(b, proto.MarshalReject(proto.RejectBadToken)) {
			t.Fatalf("pad %d: % x", pad, b)
		}
	}
	b := r.send(phone, proto.PadProbe, proto.MarshalHello("secret", "x"), addrA, t0)
	if !bytes.Equal(b, proto.MarshalAck(proto.PadProbe)) {
		t.Fatalf("probe: % x", b)
	}
	if r.Len() != 0 || len(r.pads) != 0 {
		t.Fatal("probe or bad token created a pad")
	}
}

func TestFourPadsFromOneAddress(t *testing.T) {
	r := newRelayHub(t, 4)
	for i := byte(0); i < 4; i++ {
		r.join(phone, i, addrA, t0, i)
	}
	b := r.send(phone, 4, proto.MarshalHello("secret", "x"), addrA, t0)
	if !bytes.Equal(b, proto.MarshalReject(proto.RejectFull)) {
		t.Fatalf("fifth pad: % x", b)
	}
	for i := byte(0); i < 4; i++ {
		r.state(i, 1, 100+int16(i), addrA, t0)
	}
	for i, p := range r.pads {
		if len(p.updates) != 1 || p.lastLX() != 100+int16(i) {
			t.Errorf("pad %d: %+v", i, p.updates)
		}
	}
	if !strings.Contains(r.names[3], "4 (ctl)") {
		t.Errorf("device name %q", r.names[3])
	}
}

func TestPadHotplug(t *testing.T) {
	r := newRelayHub(t, 4)
	for i := byte(0); i < 3; i++ {
		r.join(phone, i, addrA, t0, i)
	}
	r.send(phone, 1, bye, addrA, t0)
	if r.Len() != 2 || !r.pads[1].closed || r.pads[0].closed || r.pads[2].closed {
		t.Fatal("bye must close its own pad only")
	}
	r.state(2, 1, 7, addrA, t0)
	if r.pads[2].lastLX() != 7 {
		t.Fatal("other pad stopped working")
	}
	r.join(phone, 5, addrA, at(100), 3) // slot 1 is held for pad 1
	r.join(phone, 1, addrA, at(200), 1) // and it gets it back

	r.send(phone, 1, bye, addrA, at(300))
	r.join(phone, 6, addrA, at(400), 1) // held, but the only one free
}

func TestSlotHoldExpiresAndIsBounded(t *testing.T) {
	r := newRelayHub(t, 4)
	r.join(phone, 0, addrA, t0, 0)
	r.send(phone, 0, bye, addrA, t0)
	r.join(phone, 1, addrA, t0.Add(slotHold), 0)

	for i := 0; i < 3*maxSlotMemory; i++ {
		c := uint32(i)
		r.send(c, 0, proto.MarshalHello("secret", "x"), addrB, at(i))
		r.send(c, 0, bye, addrB, at(i))
	}
	if len(r.left) != maxSlotMemory {
		t.Fatalf("remembering %d slots", len(r.left))
	}
	if _, ok := r.left[key{v2: true, client: 3*maxSlotMemory - 1}]; !ok {
		t.Fatal("forgot the newest slot")
	}
}

func TestPadTimeoutIsPerPad(t *testing.T) {
	r := newRelayHub(t, 4)
	r.join(phone, 0, addrA, t0, 0)
	r.join(phone, 1, addrA, t0, 1)
	r.state(0, 1, 5, addrA, at(900))
	r.Reap(at(1100))
	if r.Len() != 1 || r.pads[0].closed || !r.pads[1].closed {
		t.Fatal("only the silent pad must time out")
	}
	if b := r.state(1, 1, 5, addrA, at(1100)); !bytes.Equal(b, proto.MarshalNeedHello()) {
		t.Fatalf("timed out pad: % x", b)
	}
}

func TestPadsSurviveBadNetwork(t *testing.T) {
	r := newRelayHub(t, 4)
	rng := rand.New(rand.NewSource(1))
	type item struct {
		pad byte
		seq uint16
	}
	var q []item
	for i := byte(0); i < 4; i++ {
		r.join(phone, i, addrA, t0, i)
	}
	// Loss and duplicates, over a sequence wraparound.
	const first, count = 65300, 500
	for n := 0; n < count; n++ {
		for i := byte(0); i < 4; i++ {
			it := item{i, uint16(first + n)}
			if rng.Float64() < 0.3 {
				continue
			}
			q = append(q, it)
			if rng.Float64() < 0.2 {
				q = append(q, it)
			}
		}
	}
	// Reordering within a window.
	for i := range q {
		j := min(i+rng.Intn(20), len(q)-1)
		q[i], q[j] = q[j], q[i]
	}
	var newest [4]int // steps after first
	for i := range newest {
		newest[i] = -1
	}
	for ms, it := range q {
		step := int(it.seq - uint16(first&0xFFFF))
		newest[it.pad] = max(newest[it.pad], step)
		r.state(it.pad, it.seq, int16(it.pad)*1000+int16(step), addrA, at(ms/4))
	}
	for i, p := range r.pads {
		if want := int16(i*1000 + newest[i]); p.lastLX() != want {
			t.Errorf("pad %d: final %d, want %d", i, p.lastLX(), want)
		}
		for n, u := range p.updates {
			if int(u.LX)/1000 != i || (n > 0 && u.LX <= p.updates[n-1].LX) {
				t.Fatalf("pad %d: update %d out of order or foreign: %d", i, n, u.LX)
			}
		}
	}
}

func TestPadTakeoverFromNewPeer(t *testing.T) {
	r := newRelayHub(t, 4)
	r.join(phone, 0, addrA, t0, 0)
	r.state(0, 500, 1, addrA, t0)
	oldRumble := r.pads[0].fn
	done := make(chan struct{})
	go func() { oldRumble(1, 1, 1); close(done) }() // for -race
	r.join(phone, 0, addrB, at(10), 0)
	<-done
	if len(r.pads) != 1 || r.Len() != 1 {
		t.Fatal("takeover must keep the pad")
	}
	r.state(0, 0, 2, addrB, at(20)) // a restarted sequence is fine
	if r.pads[0].lastLX() != 2 {
		t.Fatal("state from the new peer ignored")
	}
	if b := r.state(0, 501, 3, addrA, at(30)); !bytes.Equal(b, proto.MarshalNeedHello()) || r.pads[0].lastLX() != 2 {
		t.Fatalf("old peer still drives the pad: % x", b)
	}
	if r.send(phone, 0, bye, addrA, at(30)); r.Len() != 1 {
		t.Fatal("old peer closed the pad")
	}
	r.pads[0].fn(1, 2, 3)
	if got := r.sent[len(r.sent)-1]; got.to != addrB {
		t.Fatalf("rumble went to %v", got.to)
	}
}

func TestStrangerCannotDriveAPad(t *testing.T) {
	r := newRelayHub(t, 4)
	r.join(phone, 0, addrA, t0, 0)
	if b := r.state(0, 1, 9, addrB, t0); !bytes.Equal(b, proto.MarshalNeedHello()) {
		t.Fatalf("reply % x", b)
	}
	r.send(phone, 0, bye, addrB, t0)
	r.send(phone, 0, proto.MarshalHello("wrong", "x"), addrB, t0)
	r.state(0, 1, 5, addrA, t0)
	if r.Len() != 1 || len(r.pads[0].updates) != 1 || r.pads[0].lastLX() != 5 {
		t.Fatalf("stranger got through: %+v", r.pads[0].updates)
	}
}

type stateSink struct{ states []proto.State }

func (s *stateSink) Update(_ byte, st proto.State, _ proto.Motion) { s.states = append(s.states, st) }
func (s *stateSink) Remove(byte)                                   {}

func TestStuckInputIsReleased(t *testing.T) {
	r := newRelayHub(t, 4)
	sink := &stateSink{}
	r.cfg.Motion = sink
	r.join(phone, 0, addrA, t0, 0)
	r.state(0, 1, 9, addrA, t0)
	r.join(phone, 0, addrA, at(400), 0) // hello is not input
	r.Reap(at(499))
	if len(r.pads[0].updates) != 1 {
		t.Fatal("released too early")
	}
	r.Reap(at(500))
	r.Reap(at(600))
	if u := r.pads[0].updates; len(u) != 2 || u[1] != (proto.State{}) {
		t.Fatalf("want one neutral state: %+v", u)
	}
	if n := len(sink.states); n != 2 || sink.states[1] != (proto.State{}) {
		t.Fatalf("motion sink: %+v", sink.states)
	}
	r.state(0, 2, 9, addrA, at(700))
	if r.pads[0].lastLX() != 9 {
		t.Fatal("input not restored")
	}
	r.state(0, 3, 0, addrA, at(710)) // neutral already: nothing to release
	r.Reap(at(1300))
	if n := len(r.pads[0].updates); n != 4 {
		t.Fatalf("%d updates, want 4", n)
	}
}

func TestV1InputIsNotReleasedEarly(t *testing.T) {
	h, pads := newTestHub(1)
	h.Handle(proto.MarshalHello("secret", "p"), addrA, t0)
	h.Handle(proto.State{Seq: 1, LX: 9}.Marshal(), addrA, t0)
	h.Reap(at(900))
	if n := len((*pads)[0].updates); n != 1 {
		t.Fatalf("v1 pad got %d updates", n)
	}
}

func TestDropReleasesInput(t *testing.T) {
	r := newRelayHub(t, 4)
	r.join(phone, 0, addrA, t0, 0)
	r.state(0, 1, 9, addrA, t0)
	r.Handle(proto.MarshalHello("secret", "v1"), addrA, t0)
	r.Handle(proto.State{Seq: 1, LX: 8}.Marshal(), addrA, t0)
	r.send(phone, 0, bye, addrA, t0)
	r.Close()
	for i, p := range r.pads {
		if len(p.updates) != 2 || p.updates[1] != (proto.State{}) || !p.closed {
			t.Errorf("pad %d: %+v", i, p.updates)
		}
	}
}

func TestSeqRestart(t *testing.T) {
	for _, v2 := range []bool{false, true} {
		r := newRelayHub(t, 1)
		send := func(b []byte, ms int) {
			if v2 {
				b = proto.MarshalPad(0, phone, b)
			}
			r.Handle(b, addrA, at(ms))
		}
		send(proto.MarshalHello("secret", "x"), 0)
		send(proto.State{Seq: 900, LX: 1}.Marshal(), 0)
		send(proto.MarshalHello("secret", "x"), 400) // must not count as state
		send(proto.State{Seq: 0, LX: 2}.Marshal(), 500)
		if r.pads[0].lastLX() != 1 {
			t.Errorf("v2=%v: stale state accepted", v2)
		}
		send(proto.State{Seq: 1, LX: 3}.Marshal(), 501)
		if r.pads[0].lastLX() != 3 {
			t.Errorf("v2=%v: restarted sequence dropped", v2)
		}
	}
}

func TestRumbleRouting(t *testing.T) {
	r := newRelayHub(t, 4)
	r.join(phone, 0, addrA, t0, 0)
	r.join(phone, 7, addrA, t0, 1)
	r.join(phone+1, 0, addrB, t0, 2)
	for _, p := range r.pads {
		p.fn(1, 2, 3)
	}
	rumble := proto.MarshalRumble(1, 2, 3)
	for i, want := range []sentPkt{
		{addrA, proto.MarshalPad(0, phone, rumble)},
		{addrA, proto.MarshalPad(7, phone, rumble)},
		{addrB, proto.MarshalPad(0, phone+1, rumble)},
	} {
		if got := r.sent[i]; got.to != want.to || !bytes.Equal(got.pkt, want.pkt) {
			t.Errorf("rumble %d: % x to %v", i, got.pkt, got.to)
		}
	}
}

func TestV1AndV2Together(t *testing.T) {
	r := newRelayHub(t, 4)
	r.join(phone, 0, addrA, t0, 0)
	// v1 from the same address is a client of its own, with plain replies.
	if b := r.Handle(proto.MarshalHello("secret", "v1"), addrA, t0); !bytes.Equal(b, proto.MarshalAck(1)) {
		t.Fatalf("v1 hello: % x", b)
	}
	r.state(0, 1, 10, addrA, t0)
	r.Handle(proto.State{Seq: 1, LX: 20}.Marshal(), addrA, t0)
	if r.pads[0].lastLX() != 10 || r.pads[1].lastLX() != 20 {
		t.Fatal("input mixed up")
	}
	r.pads[1].fn(1, 2, 3)
	if !bytes.Equal(r.sent[0].pkt, proto.MarshalRumble(1, 2, 3)) {
		t.Fatalf("v1 rumble: % x", r.sent[0].pkt)
	}
	r.Handle(bye, addrA, t0)
	if r.Len() != 1 || r.pads[0].closed || !r.pads[1].closed {
		t.Fatal("v1 bye must close the v1 pad only")
	}
}

func TestRelayOverUDP(t *testing.T) {
	srv, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Skip(err)
	}
	r := newRelayHub(t, 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 512)
		for {
			n, from, err := srv.ReadFromUDPAddrPort(buf)
			if err != nil {
				return
			}
			if b := r.Handle(buf[:n], UDPPeer(from), time.Now()); b != nil {
				srv.WriteToUDPAddrPort(b, from)
			}
		}
	}()
	defer srv.Close()
	c, err := net.Dial("udp", srv.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	hello := func(pad, slot byte) {
		t.Helper()
		c.Write(proto.MarshalPad(pad, phone, proto.MarshalHello("secret", "x")))
		b := make([]byte, 64)
		n, err := c.Read(b)
		if want := proto.MarshalPad(pad, phone, proto.MarshalAck(slot)); err != nil || !bytes.Equal(b[:n], want) {
			t.Fatalf("pad %d: % x %v", pad, b[:n], err)
		}
	}
	for i := byte(0); i < 4; i++ {
		hello(i, i)
		c.Write(proto.MarshalPad(i, phone, proto.State{Seq: 1, LX: 100 + int16(i)}.Marshal()))
	}
	hello(proto.PadProbe, proto.PadProbe) // answered after the states were handled
	srv.Close()
	<-done
	for i, p := range r.pads {
		if p.lastLX() != 100+int16(i) {
			t.Errorf("pad %d: %+v", i, p.updates)
		}
	}
}

func TestDiscoverFloodIsBounded(t *testing.T) {
	r := newRelayHub(t, 1)
	for i := 0; i < 3*maxDiscover; i++ {
		ap := netip.AddrPortFrom(netip.AddrFrom4([4]byte{10, 1, byte(i >> 8), byte(i)}), 5000)
		r.Handle(proto.MarshalDiscover(), UDPPeer(ap), t0)
	}
	if n := len(r.lastDiscover); n != maxDiscover {
		t.Fatalf("remembered %d addresses", n)
	}
	r.join(phone, 0, addrA, t0, 0) // playing is not affected
}

func TestBadTokenLogIsLimited(t *testing.T) {
	var out bytes.Buffer
	h := New(Config{Token: "secret", Log: slog.New(slog.NewTextHandler(&out, nil))})
	for i := 0; i < 5000; i++ {
		h.Handle(proto.MarshalHello("guess", "x"), addrA, at(i)) // 5 s
	}
	if n := strings.Count(out.String(), "bad token"); n != 5 {
		t.Fatalf("%d lines", n)
	}
}

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{
		strings.Repeat("a", 31) + "é": strings.Repeat("a", 31),
		"G6\u202e\u0085\n pad":        "G6 pad",
		"\xff\xfe":                    "phone",
	} {
		if got := clean(in); got != want {
			t.Errorf("%q: got %q", in, got)
		}
	}
}
