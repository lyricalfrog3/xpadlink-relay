# XPadLink wire format

UDP (or Bluetooth, see below), little endian, default port 9777. Every packet starts with magic `0xA7`, then a type byte.

| Type | Name | Dir | Payload |
|------|------|-----|---------|
| 1 | hello | phone → PC | `token \0 name`. Sent every 1 s, doubles as keepalive |
| 2 | ack | PC → phone | slot (0 based) |
| 3 | need-hello | PC → phone | none. Sent when state arrives from an unknown address |
| 4 | state | phone → PC | 18 bytes, see below |
| 5 | bye | phone → PC | none |
| 6 | discover | phone → PC | none. Broadcast to `255.255.255.255:9777` |
| 7 | announce | PC → phone | port u16, hostname. Never contains the token |
| 8 | reject | PC → phone | reason: 1 wrong token, 2 server full, 3 unsupported protocol version. Sent in reply to hello (3: to any type 11 packet) |
| 9 | rumble | PC → phone | strong u16, weak u16, ms u16. ms 0 means until stopped, strong and weak 0 means stop |
| 10 | motion | phone → PC | 28 bytes, see below. Up to 60 Hz while motion is on |
| 11 | pad | both | protocol v2: one of the packets above, for one of several pads. See below |

## State packet (type 4)

| Offset | Size | Field |
|--------|------|-------|
| 0 | 1 | magic `0xA7` |
| 1 | 1 | type `4` |
| 2 | 2 | seq u16 |
| 4 | 4 | buttons u32 |
| 8 | 2 each | lx, ly, rx, ry (i16, y positive is down) |
| 16 | 1 each | lt, rt (u8, 0 to 255) |

Buttons (bit): A 0, B 1, X 2, Y 3, LB 4, RB 5, Back 6, Start 7, Guide 8, L3 9, R3 10,
D-pad up 11, down 12, left 13, right 14.

## Motion packet (type 10)

| Offset | Size | Field |
|--------|------|-------|
| 2 | 2 | seq u16 |
| 4 | 4 each | accel x, y, z (f32, g) |
| 16 | 4 each | gyro x, y, z (f32, deg/s) |

Axes are the pad frame: x right, y up the screen, z out of the screen, for a phone held landscape.
On a phone without a gyroscope the app computes the gyro values from successive rotation-vector samples; the packet is the same.
The server republishes them over the Cemuhook DSU protocol (UDP `127.0.0.1:26760`) unchanged. Cemu treats DSU motion like SDL gamepad sensors (x right, y toward the top, z toward the player, counter-clockwise positive), which is this frame. A sample older than 500 ms counts as zero.

## Pad packet (type 11, protocol v2)

Relay mode: one phone owns several player slots. Each packet is a complete v1 packet behind an 8 byte header, in both directions, so ack, need-hello, reject, state, rumble and bye all carry a pad id.

| Offset | Size | Field |
|--------|------|-------|
| 0 | 1 | magic `0xA7` |
| 1 | 1 | type `11` |
| 2 | 1 | version, `2` |
| 3 | 1 | pad id, 0 to 15, chosen by the phone. `0xFF` is the link probe |
| 4 | 4 | client id u32, random per app install |
| 8 | rest | a v1 packet with its own magic and type: hello, state or bye from the phone; ack, need-hello, reject or rumble from the PC |

- Every pad says its own hello (with the token) and has its own slot, `seq` and 3 s timeout. One pad leaving doesn't touch the others.
- A hello on the link probe checks the token and gets an ack with slot `0xFF`. It takes no slot.
- The server knows a pad by client id and pad id. A hello with the right token from a new address takes the pad over; any other packet from an address that isn't the pad's current one is refused.
- A pad that comes back gets its old slot if it is free. For a minute, new pads prefer other slots.
- A pad with no state for 500 ms is released (no buttons, centred axes) until its next state.
- Another version gets a reject with reason 3. Servers older than v2 ignore type 11.
- Packets without this header (protocol v1, one pad per address) still work.

## Bluetooth

The same packets also travel over a Bluetooth Classic RFCOMM stream, for phones that have no shared Wi-Fi with the PC.
The PC (Linux, BlueZ) registers a server profile with service UUID `6f1d8a52-3c1e-4b7a-9e0d-5a7c2f4b8d11`, so the phone finds the channel by UUID. The SDP record is published by hand on RFCOMM channel 22, because BlueZ builds no record for a custom UUID and the phone's lookup would fail. The phone must be paired with the PC first, in the system settings.

A stream has no packet boundaries, so each packet is prefixed with its length as a u16. A length of 0 or above 512 is invalid: close the connection.

| Offset | Size | Field |
|--------|------|-------|
| 0 | 2 | length of the packet, u16 |
| 2 | length | the packet, exactly as over UDP |

A Bluetooth client is identified by the device address, so a reconnect finds its session and player slot. Discover and announce are not used. Everything else, including hello as keepalive and the 3 s timeout, is the same as over UDP.
Source of truth: `server/bt/bt.go` and `app/kotlin/BtLink.kt`.

## Rules

- The phone sends state when it changes and at least every 100 ms, so a lost packet heals fast.
- The server drops state with a stale or duplicate `seq` (wraparound aware), unless the last one is older than 500 ms (the sender restarted).
- A client silent for 3 s loses its virtual pad.
- Discover replies are limited to one per 200 ms per source address.

Source of truth: `server/proto/proto.go` and `app/lib/protocol.dart`. Keep them in sync.
