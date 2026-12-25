// Package hub tracks client sessions and maps each one to a virtual pad.
// A Hub is not safe for concurrent use: drive it from a single goroutine.
package hub

import (
	"crypto/subtle"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"strings"
	"time"
	"unicode"

	"xpadlink/proto"
	"xpadlink/vpad"
)

// Peer identifies a client link: "udp:1.2.3.4:5000" or "bt:AA:BB:CC:DD:EE:FF".
// A Bluetooth peer is keyed by the device address, so a reconnect finds its session.
type Peer string

func UDPPeer(a netip.AddrPort) Peer { return Peer("udp:" + a.String()) }
func BTPeer(mac string) Peer        { return Peer("bt:" + strings.ToUpper(mac)) }

// ip returns the source IP of a UDP peer, false for any other link.
func (p Peer) ip() (netip.Addr, bool) {
	rest, ok := strings.CutPrefix(string(p), "udp:")
	if !ok {
		return netip.Addr{}, false
	}
	ap, err := netip.ParseAddrPort(rest)
	if err != nil {
		return netip.Addr{}, false
	}
	return ap.Addr().Unmap(), true
}

type Config struct {
	Token   string        // shared secret clients must present in hello
	MaxPads int           // max simultaneous pads
	Timeout time.Duration // drop a client after this much silence
	New     vpad.Factory

	// Send writes a datagram to a client. Needed for rumble, which the server
	// initiates; it must be safe to call from any goroutine.
	Send func(to Peer, pkt []byte)

	// Motion, if set, receives every pad update with the latest motion sample.
	Motion MotionSink

	// Announced to clients that broadcast a discover probe.
	Port     uint16
	Hostname string
	Log      *slog.Logger // nil discards
}

// MotionSink consumes pad state plus motion, e.g. a DSU server for Cemu.
type MotionSink interface {
	Update(slot byte, st proto.State, m proto.Motion)
	Remove(slot byte)
}

// motionStale is how long a motion sample stays valid. A phone that stops
// sending it (motion switched off) must not leave the last tilt applied.
const motionStale = 500 * time.Millisecond

// stateStale is how long a state counts as current. After it any sequence number
// is accepted (the sender restarted), and a v2 pad is released: its app refreshes
// the state every 100 ms, so silence means a dead link, not a held button.
const stateStale = 500 * time.Millisecond

// A slot is kept for the v2 pad that left it for slotHold, unless no other is free.
const (
	slotHold      = time.Minute
	maxSlotMemory = 64
)

// key identifies a session: v1 by peer only, v2 by client and pad only.
type key struct {
	peer   Peer
	v2     bool
	client uint32
	pad    byte
}

// wrap puts a packet for the session's client in its envelope, if it uses one.
func (k key) wrap(pkt []byte) []byte {
	if !k.v2 || pkt == nil {
		return pkt
	}
	return proto.MarshalPad(k.pad, k.client, pkt)
}

type leftSlot struct {
	slot byte
	at   time.Time
}

type session struct {
	peer     Peer // where the client is now; a v2 client may move
	state    proto.State
	motion   proto.Motion
	motionAt time.Time

	pad      vpad.Pad
	slot     byte
	name     string
	lastSeen time.Time // any packet
	stateAt  time.Time // last accepted state
	lastSeq  uint16
	haveSeq  bool
}

// discoverMinGap limits announce replies per source address, so the server
// can't be used to amplify traffic at a spoofed address.
const discoverMinGap = 200 * time.Millisecond

// maxDiscover bounds lastDiscover: one host can use any number of IPv6 addresses.
const maxDiscover = 1024

type Hub struct {
	cfg          Config
	sessions     map[key]*session
	left         map[key]leftSlot // slots of departed v2 pads
	lastDiscover map[netip.Addr]time.Time
	lastBadToken time.Time // last one logged
}

func New(cfg Config) *Hub {
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if cfg.MaxPads <= 0 {
		cfg.MaxPads = 4
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 3 * time.Second
	}
	cfg.Hostname = clean(cfg.Hostname)
	return &Hub{
		cfg:          cfg,
		sessions:     map[key]*session{},
		left:         map[key]leftSlot{},
		lastDiscover: map[netip.Addr]time.Time{},
	}
}

// Handle processes one datagram and returns an optional reply for the sender.
func (h *Hub) Handle(pkt []byte, from Peer, now time.Time) []byte {
	if len(pkt) < 2 || pkt[0] != proto.Magic {
		h.cfg.Log.Debug("ignored packet", "from", from, "len", len(pkt))
		return nil
	}
	switch pkt[1] {
	case proto.TypeHello:
		return h.hello(pkt, key{peer: from}, from, now)
	case proto.TypeState:
		return h.state(pkt, key{peer: from}, from, now)
	case proto.TypeMotion:
		s := h.sessions[key{peer: from}]
		if s == nil {
			return proto.MarshalNeedHello()
		}
		m, err := proto.ParseMotion(pkt)
		if err != nil {
			return nil
		}
		if !s.motionAt.IsZero() && !proto.Newer(m.Seq, s.motion.Seq) && now.Sub(s.motionAt) < motionStale {
			return nil
		}
		s.motion, s.motionAt, s.lastSeen = m, now, now
		h.pushMotion(s, now)
	case proto.TypeBye:
		h.drop(key{peer: from}, "bye", now)
	case proto.TypeDiscover:
		return h.discover(from, now)
	case proto.TypePad:
		return h.handlePad(pkt, from, now)
	}
	return nil
}

// handlePad processes a v2 envelope. Replies carry the same pad and client.
func (h *Hub) handlePad(pkt []byte, from Peer, now time.Time) []byte {
	version, pad, client, inner, err := proto.ParsePad(pkt)
	if err != nil {
		return nil
	}
	k := key{v2: true, client: client, pad: pad}
	if version != proto.Version {
		h.cfg.Log.Debug("unsupported protocol version", "from", from, "version", version)
		return k.wrap(proto.MarshalReject(proto.RejectVersion))
	}
	if len(inner) < 2 || inner[0] != proto.Magic || (pad > proto.MaxPadID && pad != proto.PadProbe) {
		return nil
	}
	if pad == proto.PadProbe {
		if inner[1] != proto.TypeHello {
			return nil
		}
		_, reject, ok := h.auth(inner, from, now)
		if !ok {
			return k.wrap(reject)
		}
		return k.wrap(proto.MarshalAck(proto.PadProbe))
	}
	switch inner[1] {
	case proto.TypeHello:
		return k.wrap(h.hello(inner, k, from, now))
	case proto.TypeState:
		return k.wrap(h.state(inner, k, from, now))
	case proto.TypeBye:
		if s := h.sessions[k]; s != nil && s.peer == from {
			h.drop(k, "bye", now)
		}
	}
	return nil
}

func (h *Hub) state(pkt []byte, k key, from Peer, now time.Time) []byte {
	s := h.sessions[k]
	if s == nil || s.peer != from {
		return proto.MarshalNeedHello()
	}
	st, err := proto.ParseState(pkt)
	if err != nil {
		return nil
	}
	if s.haveSeq && !proto.Newer(st.Seq, s.lastSeq) && now.Sub(s.stateAt) <= stateStale {
		return nil // stale or duplicate (UDP reordering)
	}
	s.lastSeq, s.haveSeq, s.lastSeen, s.stateAt = st.Seq, true, now, now
	h.apply(s, st)
	h.pushMotion(s, now)
	return nil
}

func (h *Hub) apply(s *session, st proto.State) {
	if err := s.pad.Update(st); err != nil {
		h.cfg.Log.Error("pad update failed", "from", s.peer, "player", s.slot+1, "err", err)
	}
	s.state = st
}

func (h *Hub) pushMotion(s *session, now time.Time) {
	if h.cfg.Motion == nil {
		return
	}
	m := s.motion
	if now.Sub(s.motionAt) > motionStale {
		m = proto.Motion{}
	}
	h.cfg.Motion.Update(s.slot, s.state, m)
}

func (h *Hub) discover(from Peer, now time.Time) []byte {
	ip, ok := from.ip()
	if !ok {
		return nil // discovery is a Wi-Fi broadcast thing
	}
	last, known := h.lastDiscover[ip]
	if (known && now.Sub(last) < discoverMinGap) || (!known && len(h.lastDiscover) >= maxDiscover) {
		h.cfg.Log.Debug("discover rate limited", "from", from)
		return nil
	}
	h.lastDiscover[ip] = now
	h.cfg.Log.Debug("discover probe answered", "from", from)
	return proto.MarshalAnnounce(h.cfg.Port, h.cfg.Hostname)
}

// auth checks a hello's token. If it fails, reject is the reply (nil for garbage).
func (h *Hub) auth(pkt []byte, from Peer, now time.Time) (name string, reject []byte, ok bool) {
	token, name, err := proto.ParseHello(pkt)
	if err != nil {
		h.cfg.Log.Debug("bad hello packet", "from", from, "err", err)
		return "", nil, false
	}
	if subtle.ConstantTimeCompare([]byte(token), []byte(h.cfg.Token)) != 1 {
		if now.Sub(h.lastBadToken) >= time.Second { // a flood of guesses must not fill the log
			h.lastBadToken = now
			h.cfg.Log.Warn("bad token", "from", from)
		}
		return "", proto.MarshalReject(proto.RejectBadToken), false
	}
	return name, nil, true
}

func (h *Hub) hello(pkt []byte, k key, from Peer, now time.Time) []byte {
	name, reject, ok := h.auth(pkt, from, now)
	if !ok {
		return reject
	}
	s := h.sessions[k]
	if s == nil {
		slot, ok := h.freeSlot(k, now)
		if !ok {
			h.cfg.Log.Warn("rejected, no free slot", "from", from, "max", h.cfg.MaxPads)
			return proto.MarshalReject(proto.RejectFull)
		}
		name = clean(name)
		pad, err := h.cfg.New(fmt.Sprintf("XPadLink - Xbox Controller %d (%s)", slot+1, name))
		if err != nil {
			h.cfg.Log.Error("create pad failed", "from", from, "err", err)
			return nil
		}
		s = &session{peer: from, pad: pad, slot: slot, name: name}
		h.routeRumble(s, k)
		h.sessions[k] = s
		delete(h.left, k)
		h.cfg.Log.Info("client joined", "from", from, "player", slot+1, "name", name)
	} else if s.peer != from {
		h.cfg.Log.Info("client moved", "from", from, "was", s.peer, "player", s.slot+1, "name", s.name)
		s.peer, s.haveSeq = from, false
		h.routeRumble(s, k)
	}
	s.lastSeen = now
	return proto.MarshalAck(s.slot)
}

// routeRumble sends the pad's vibration to the session's current peer. The
// callback runs on other goroutines, so it only captures copies.
func (h *Hub) routeRumble(s *session, k key) {
	r, ok := s.pad.(vpad.Rumbler)
	if !ok || h.cfg.Send == nil {
		return
	}
	to, send := s.peer, h.cfg.Send
	r.OnRumble(func(strong, weak, ms uint16) {
		send(to, k.wrap(proto.MarshalRumble(strong, weak, ms)))
	})
}

// Reap drops pads that went silent and releases the input of v2 pads whose
// state stopped arriving.
func (h *Hub) Reap(now time.Time) {
	for k, s := range h.sessions {
		if now.Sub(s.lastSeen) > h.cfg.Timeout {
			h.drop(k, "timeout", now)
		} else if k.v2 && now.Sub(s.stateAt) >= stateStale && !neutral(s.state) {
			h.cfg.Log.Debug("no state, input released", "from", s.peer, "player", s.slot+1)
			h.apply(s, proto.State{})
			h.pushMotion(s, now)
		}
	}
	for ip, t := range h.lastDiscover {
		if now.Sub(t) > time.Minute {
			delete(h.lastDiscover, ip)
		}
	}
}

func (h *Hub) Close() {
	for k := range h.sessions {
		h.drop(k, "shutdown", time.Now())
	}
}

func (h *Hub) Len() int { return len(h.sessions) }

func neutral(st proto.State) bool {
	st.Seq = 0
	return st == proto.State{}
}

func (h *Hub) drop(k key, why string, now time.Time) {
	s := h.sessions[k]
	if s == nil {
		return
	}
	h.apply(s, proto.State{}) // nothing may stay pressed
	s.pad.Close()
	if h.cfg.Motion != nil {
		h.cfg.Motion.Update(s.slot, proto.State{}, proto.Motion{}) // or the last tilt stays applied
		h.cfg.Motion.Remove(s.slot)
	}
	delete(h.sessions, k)
	if k.v2 {
		h.rememberSlot(k, leftSlot{s.slot, now})
	}
	h.cfg.Log.Info("client left", "from", s.peer, "player", s.slot+1, "name", s.name, "reason", why)
}

// rememberSlot records the slot a v2 pad left, forgetting the oldest when full.
func (h *Hub) rememberSlot(k key, l leftSlot) {
	h.left[k] = l
	if len(h.left) <= maxSlotMemory {
		return
	}
	oldest := k
	for o, v := range h.left {
		if v.at.Before(h.left[oldest].at) {
			oldest = o
		}
	}
	delete(h.left, oldest)
}

// freeSlot picks a slot for a new session: the lowest free one, but a v2 pad
// prefers its previous slot and avoids those other v2 pads just left.
func (h *Hub) freeSlot(k key, now time.Time) (byte, bool) {
	used := map[byte]bool{}
	for _, s := range h.sessions {
		used[s.slot] = true
	}
	if k.v2 {
		if l, ok := h.left[k]; ok && !used[l.slot] {
			return l.slot, true
		}
		held := map[byte]bool{}
		for _, l := range h.left {
			if now.Sub(l.at) < slotHold {
				held[l.slot] = true
			}
		}
		for i := 0; i < h.cfg.MaxPads; i++ {
			if !used[byte(i)] && !held[byte(i)] {
				return byte(i), true
			}
		}
	}
	for i := 0; i < h.cfg.MaxPads; i++ {
		if !used[byte(i)] {
			return byte(i), true
		}
	}
	return 0, false
}

func clean(name string) string {
	name = strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(name, ""))
	if len(name) > 32 {
		name = strings.ToValidUTF8(name[:32], "") // don't cut a character in half
	}
	if name == "" {
		name = "phone"
	}
	return name
}
