package main

import (
	"errors"
	"fmt"
	"log"
	"math"
	"math/rand/v2"
	"net"
	"time"

	"xpadlink/proto"
)

const hotplugAway = 2 * time.Second

type simPad struct {
	id        byte
	name      string
	slot      int // -1 until acked
	oldSlot   int // slot before the hotplug, -1 if it never left
	away      bool
	seq       uint16
	nextHello time.Time
}

// relay simulates a phone with n controllers on one socket (protocol v2). Every
// pad taps its own button and circles its stick at its own phase. It reports
// whether every pad got a slot, also after a hotplug.
func relay(conn net.Conn, token string, n int, dur time.Duration, loss float64, hotplug bool) bool {
	client := rand.Uint32()
	pads := make([]*simPad, n)
	for i := range pads {
		pads[i] = &simPad{id: byte(i), name: fmt.Sprintf("xpadsim %d", i+1), slot: -1, oldSlot: -1}
	}
	var sent, lost int
	send := func(p *simPad, inner []byte) {
		sent++
		if rand.Float64() < loss {
			lost++
			return
		}
		conn.Write(proto.MarshalPad(p.id, client, inner))
	}
	bye := func(p *simPad) {
		for range 3 { // it is never acknowledged, so make losing it unlikely
			send(p, []byte{proto.Magic, proto.TypeBye})
		}
	}

	in := make(chan []byte, 64)
	go func() {
		for {
			b := make([]byte, 64)
			n, err := conn.Read(b)
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if err == nil { // e.g. "connection refused" while the server is down
				in <- b[:n]
			}
		}
	}()

	start := time.Now()
	leaveAt := (dur - hotplugAway) / 2
	last := pads[n-1]
	tick := time.NewTicker(16 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case b := <-in:
			_, id, c, inner, err := proto.ParsePad(b)
			if err == nil && c == client && int(id) < n && len(inner) >= 2 {
				pads[id].receive(inner)
			}
			continue
		case <-tick.C:
		}
		now := time.Now()
		el := now.Sub(start)
		if el > dur {
			break
		}
		if hotplug && last.oldSlot < 0 && last.slot >= 0 && el > leaveAt {
			log.Printf("%s: leaving player %d for %v", last.name, last.slot+1, hotplugAway)
			last.oldSlot, last.slot, last.away = last.slot, -1, true
			leaveAt = el
			bye(last)
		}
		if last.away && el > leaveAt+hotplugAway {
			last.away, last.nextHello = false, now
		}
		for i, p := range pads {
			if p.away {
				continue
			}
			if !now.Before(p.nextHello) {
				send(p, proto.MarshalHello(token, p.name))
				p.nextHello = now.Add(time.Second)
				if p.slot < 0 {
					p.nextHello = now.Add(200 * time.Millisecond)
				}
			}
			if p.slot < 0 {
				continue
			}
			a := el.Seconds()*2 + 2*math.Pi*float64(i)/float64(n)
			p.seq++
			st := proto.State{
				Seq: p.seq,
				LX:  int16(math.Cos(a) * 32000),
				LY:  int16(math.Sin(a) * 32000),
			}
			if el%time.Second < 200*time.Millisecond {
				st.Buttons = 1 << (i % 15)
			}
			send(p, st.Marshal())
		}
	}

	ok := true
	for _, p := range pads {
		if p.slot < 0 {
			log.Printf("%s: no ack from server", p.name)
			ok = false
			continue
		}
		bye(p)
	}
	if hotplug && last.oldSlot < 0 {
		log.Printf("%s: hotplug did not run", last.name)
		ok = false
	}
	log.Printf("done: %d packets, %d dropped on purpose", sent, lost)
	return ok
}

func (p *simPad) receive(b []byte) {
	switch b[1] {
	case proto.TypeAck:
		if p.away || len(b) < 3 || p.slot == int(b[2]) {
			return
		}
		p.slot = int(b[2])
		if p.oldSlot >= 0 {
			log.Printf("%s: rejoined as player %d (was player %d)", p.name, p.slot+1, p.oldSlot+1)
		} else {
			log.Printf("%s: joined as player %d", p.name, p.slot+1)
		}
	case proto.TypeNeedHello:
		p.nextHello = time.Time{}
	case proto.TypeReject:
		if len(b) >= 3 {
			log.Printf("%s: rejected, reason %d", p.name, b[2])
		}
	case proto.TypeRumble:
		if strong, weak, ms, err := proto.ParseRumble(b); err == nil {
			log.Printf("%s: rumble: strong=%d weak=%d ms=%d", p.name, strong, weak, ms)
		}
	}
}
