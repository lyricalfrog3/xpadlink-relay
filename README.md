<p align="center"><img src="app/assets/logo.png" width="120" alt="XPadLink Relay logo"></p>

# XPadLink Relay

[![CI](https://github.com/lyricalfrog3/xpadlink-relay/actions/workflows/ci.yml/badge.svg)](https://github.com/lyricalfrog3/xpadlink-relay/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

Connect several controllers to an Android phone, by USB hub or Bluetooth, and play with all of them on your Linux PC over Wi-Fi. Each controller becomes its own virtual Xbox 360 pad.

```
controller 1 --USB----+
controller 2 --USB----+-- phone --UDP over Wi-Fi--> xpadlinkd --/dev/uinput--> 4 virtual Xbox 360 pads
controller 3 --BT-----+
controller 4 --BT-----+
```

It suits a PC in one room and a TV in another: stream the picture with something like Sunshine and Moonlight, and let a phone by the couch carry the controllers. XPadLink Relay handles input only, not video.

![Relay screen with four controllers](docs/images/relay.png)

*Example with simulated controllers.*

This is a fork of [XPadLink](https://github.com/josuebrunel/xpadlink) by Josue Kouka, which turns one phone into one gamepad. That mode is still here. [What this fork changes](#differences-from-xpadlink).

## Contents

- [Features](#features)
- [Quick start](#quick-start)
- [Relay mode](#relay-mode)
- [Phone as a gamepad](#phone-as-a-gamepad)
- [Bluetooth to the PC](#bluetooth-to-the-pc)
- [Vibration and motion](#vibration-and-motion)
- [Calibration](#calibration)
- [Run in the background](#run-in-the-background)
- [Security](#security)
- [Troubleshooting](#troubleshooting)
- [Reference](#reference)
- [Differences from XPadLink](#differences-from-xpadlink)
- [Development](#development)
- [License](#license)

## Features

- Several controllers on one phone, USB and Bluetooth mixed, one virtual pad and player number each.
- Join and leave at any time. A controller that comes back gets its old player number if it is free.
- Virtual Xbox 360 pads (`045e:028e`), so SDL, Steam, Proton and browsers work without mapping.
- Rumble goes back to the right controller, where Android can drive its motors.
- Changes are sent at once and repeated every 100 ms, so a lost packet heals. If the link dies, held buttons are released.
- The app finds your PC on Wi-Fi by itself. A token keeps other people on your network from sending input.
- Or use the phone itself as a gamepad, with touch controls and motion for Cemu.

## Quick start

You need a Linux PC, an Android phone (7.0 or newer), and both on the same network.

### 1. Server (Linux PC)

Build it (Go 1.22+), or take `xpadlinkd-linux-amd64.tar.gz` (or `arm64`) from the [Releases](https://github.com/lyricalfrog3/xpadlink-relay/releases) page if there is one:

```sh
git clone https://github.com/lyricalfrog3/xpadlink-relay && cd xpadlink-relay
make build            # produces server/xpadlinkd
```

One-time setup so you can create virtual pads without root, then log out and back in:

```sh
make uinput-setup     # loads uinput, installs the udev rule, adds you to the input group
make firewall         # only if you use ufw: opens UDP 9777
```

Start it. It prints the token and the addresses to use:

```sh
server/xpadlinkd
```

It keeps the token for next time. `server/xpadlinkd token` shows it again.

### 2. App (Android)

Install `xpadlink-relay.apk` from the [Releases](https://github.com/lyricalfrog3/xpadlink-relay/releases) page (allow "install unknown apps" when Android asks), or build it with the [Flutter SDK](https://docs.flutter.dev/get-started/install) and a phone with USB debugging:

```sh
make app              # generates app/xpadlink_app (code, icon, permissions)
make app-run          # builds and runs on the connected phone
```

### 3. Play

1. Open the app and tap your PC under the **Wi-Fi** tab, or type its address.
2. Enter the token and press **Relay**. **Save** keeps the server for next time.
3. Connect controllers to the phone. Each one shows up with its player number.

Check it on the PC with `evtest` (pick `XPadLink - Xbox Controller 1`) or <https://hardwaretester.com/gamepad>.

![Connect screen](docs/images/connect.png)

## Relay mode

The app opens straight into it once a server is known. **Back** on the screen returns to the server list. The phone itself takes no player slot.

- The list shows each controller's name, USB or BT, player number and live input.
- The sun icon dims the screen. Tap to wake it.
- **Keep the app open and the screen on.** Android sends controller input to the focused app only. When the app loses focus, every button is released.
- **Set multi-mode controllers to Xbox (X-input) mode.** In a phone game mode (V3 on the BSP G6) they fake screen taps instead of being a gamepad. The app says so and ignores them.
- More than 4 controllers: start the server with `-max 8`, for example. Many games stop at 4.
- Android doesn't tell apps how a controller is connected. The app infers it from the USB device list and shows `?` when it can't tell.
- Identical controllers without a serial number can swap players if they all reconnect in another order.
- A controller's touchpad and motion sensor are ignored. Anything skipped is logged: `adb logcat -s xpadlink`.

Tested on hardware so far, on a Poco F7: a DualSense over USB, and a BSP G6 over Bluetooth in X mode. Three controllers at once work; four have only been simulated. Reports about other controllers are welcome; [docs/RELAY_CHECKLIST.md](docs/RELAY_CHECKLIST.md) is a step by step test.

## Phone as a gamepad

Press **Use phone as gamepad** instead of **Relay**. You get touch controls and one player slot. Several phones can join, and mix with a relay phone.

<table>
  <tr>
    <td><img src="docs/images/app-controller-pad.png" alt="Touch controller with the Back button, player ring and link chip"></td>
    <td><img src="docs/images/app-controller-hidden.png" alt="Hidden controls view with the logo and live stick values"></td>
  </tr>
</table>

You can plug in one controller here too; the touch controls then hide. In the top bar, the eye hides the touch controls, the rotation icon turns motion on or off, the tune icon opens [calibration](#calibration), and the flip icon turns the screen upside down.

## Bluetooth to the PC

The phone can reach the PC over Bluetooth instead of Wi-Fi. Wi-Fi and Bluetooth phones can play at the same time. It needs Linux with BlueZ (`bluetoothd`, which every desktop has).

1. Pair the phone with the PC once, in the Bluetooth settings of both.
2. Start `xpadlinkd`. It logs `bluetooth listening` (turn it off with `-bt=false`).
3. In the app, open the **Bluetooth** tab and press **Show paired devices** (Android 12 and later asks for the Bluetooth permission). Tap your PC, enter the token, press **Relay** or **Use phone as gamepad**. **Save** keeps it under **Saved**.

Same controls, vibration and motion as on Wi-Fi. If the connect fails, run `bluetoothctl trust <phone-address>` on the PC, and check that `bluetoothctl show` says `Powered: yes`.
If the PC doesn't show up when you pair from the phone, run `bluetoothctl pairable on` and `bluetoothctl discoverable on` on the PC first, or start the pairing from the PC.

## Vibration and motion

### Vibration

A game's rumble goes to the phone, or to your controller if it has motors. Nothing to set up. It is sent as media vibration, so it works even when "touch vibration" is off in the phone settings.
Check it without a game: connect the phone, then run `go run ./cmd/xpadrumble` in `server/`.

### Motion (gyro) in Cemu

**Experimental.** Some Wii U games need the GamePad's motion sensors, like the maze shrines in Breath of the Wild.
The app sends the phone's gyro and accelerometer, and `xpadlinkd` serves them to Cemu as a DSU (Cemuhook) server on `127.0.0.1:26760`.

1. In Cemu, open **Options, Input settings** and set the emulated controller to **Wii U GamePad**.
2. Add a controller with the API **DSUController**, server `127.0.0.1`, port `26760`, and the controller index matching your player number minus one.
3. Hold the phone landscape, like a GamePad, and press **Calibrate** in Cemu.

<img src="docs/images/cemu-input.png" width="480" alt="Cemu input settings with the pad mapped">

No gyroscope on the phone? Many budget phones have none. The app then derives the turn rate from the rotation vector (accelerometer plus magnetometer). It's noisier and drifts near magnets.
On such a phone the BOTW maze shrine is not working yet (see [Known gaps](#known-gaps)).
Use `-dsu ""` to turn the motion server off.

## Calibration

Open it with the tune icon in the controller screen's top bar. It has three tabs, and each one has its own **Save** and **Reset**.
Values are stored on the phone, per controller name, and applied in the app before anything is sent. The server and the wire format don't change.

- **Triggers.** Pull both triggers all the way, then let go. The app learns the lowest and highest value your pad reports and rescales that range to 0..255. This matters for Hall effect triggers, which rarely reach 100%, and for racing games that use them as throttle and brake. **Start over** clears the readings if you pulled badly.
- **Sticks.** With both sticks at rest, press **Set center**, then spin each stick around the edge. The app saves the resting center and how far each axis reaches. The deadzone slider (8% by default) is applied after that.
- **Motion.** Lay the phone flat and still, then press **Measure gyro**. Two seconds of readings become the gyro zero point, so the cursor stops drifting. If tilting the phone left moves the cursor right in Cemu, switch on **Flip roll**. Motion settings belong to the phone, not to a controller.

Triggers and sticks need a physical controller that has sent some input. Press a button first. The touch controls are not calibrated.

A pad that reports an analog trigger axis is read as analog. The L2/R2 key is only used as an on/off fallback for pads with no analog trigger axis.

## Run in the background

`xpadlinkd install` registers a per-user service that starts at login and restarts on failure.
The token is saved once and reused, so the phone never needs a new one.

| | Linux | macOS | Windows |
|---|---|---|---|
| Install | `xpadlinkd install` | `xpadlinkd install` | `xpadlinkd install` |
| Mechanism | systemd user unit | launchd LaunchAgent | scheduled task at logon |
| Logs | `journalctl --user -u xpadlinkd -f` | `~/Library/Logs/xpadlinkd.log` | Task Scheduler history |
| Stop and remove | `xpadlinkd uninstall` | `xpadlinkd uninstall` | `xpadlinkd uninstall` |
| Token file | `~/.config/xpadlink/token` | `~/Library/Application Support/xpadlink/token` | `%AppData%\xpadlink\token` |

- Pass server flags after `install`: `xpadlinkd install -max 2 -log-level debug`.
- Show the token any time: `xpadlinkd token`.
- Linux: to start at boot instead of at login, run `loginctl enable-linger $USER`.
- Keep the binary where it is: the service points at its current path. Run `install` again after moving it.
- macOS and Windows can run the daemon, but only Linux can create the virtual pad (uinput). Use `-dry` there.

## Security

XPadLink Relay is made for a home network you trust.

- Clients need the token. Without it nobody can create a pad or send input.
- **Wi-Fi traffic is not encrypted.** Someone who can capture traffic on your network can read the token and what you press. Don't use it on public or shared Wi-Fi, and don't forward the port to the internet.
- With the token, someone can only send gamepad input: no keyboard, mouse or commands.
- **The app sends the token to the last server's address when it opens, on whatever network the phone is on.** On a strange network, a device at the same address would receive it.
- Tokens are random and 16 characters long. A token from the original XPadLink has only 8 and can be guessed in hours: delete `~/.config/xpadlink/token` and restart the server to get a new one.
- Prefer the token file over `-token`: other users on the PC can see a program's arguments.
- `make uinput-setup` adds you to the `input` group. Any program you run can then read all input devices, keyboards included.

Found a vulnerability? See [SECURITY.md](SECURITY.md).

## Troubleshooting

| Problem | Fix |
|---------|-----|
| A controller doesn't show up, or it moves the app around | It is in a phone game mode. Switch it to Xbox (X-input) mode, remove it in the Android Bluetooth settings and pair it again |
| "No answer" in Relay mode | The server is off, blocked by a firewall, or the original XPadLink server, which has no relay support |
| Input stops when the screen turns off | Expected: Android only sends controller input to the open app. Use the dim button instead |
| The phone gamepad mode never connects, and the app log says `not the server` | The PC answers from another address, for example over Ethernet and Wi-Fi at once. Enter that address instead |
| App says **Wrong token** | Run `xpadlinkd token` and re-enter it |
| App says **Server full** | Raise `-max`, or disconnect a controller |
| No servers under the Wi-Fi tab | Same Wi-Fi subnet? Guest networks block it. Type `ip:9777` instead. Check the firewall for UDP 9777 |
| `permission denied: /dev/uinput` | Run `make uinput-setup`, then log out and in |
| Game does not see the pad | `evtest` should list `XPadLink - ...`. Cemu may show the generic SDL name "Xbox 360 Controller" |
| Plugged-in controller not detected | A USB-C controller needs the phone's only port. Use wireless adb: `adb tcpip 5555 && adb connect <phone-ip>:5555`, then unplug the cable |
| Triggers act like on/off buttons | Open Calibration, pull each trigger fully on the **Triggers** tab and save. If it still jumps to full, open an issue with the controller model and the app log |
| Stick drifts or never reaches full | Calibrate it on the **Sticks** tab, or raise the deadzone |
| Screen is upside down | Press the flip icon in the app's top bar |
| Cemu shows no motion | `ss -ulnp \| grep 26760` should list `xpadlinkd`, and the daemon log should say `dsu: client subscribed` once the DSUController is added. `motion unavailable` in the app log means the phone has no gyroscope and no rotation vector sensor. Check the rotation icon is on |
| Motion is wrong in a game | Press **Calibrate** in Cemu with the phone held steady. In the app, measure the gyro on the **Motion** tab, and try **Flip roll** if left and right are swapped. Open an issue with the game and what happens |
| Bluetooth connect fails | Pair first. Then `bluetoothctl trust <phone-address>`. `xpadlinkd` must log `bluetooth listening`; if it says `bluetooth disabled`, `bluetoothd` is not running |
| Input lags or drops | Watch the app log: `adb logcat -v time xpadlink:V flutter:V '*:S'`. A `link:` line every 5 s shows acks and send failures |

## Reference

### Flags

| Flag | Default | Meaning |
|------|---------|---------|
| `-listen` | `:9777` | UDP address |
| `-token` | saved token | Shared secret. Order: flag, `$XPADLINK_TOKEN`, token file (created on first run) |
| `-max` | `4` | Max simultaneous controllers, 1 to 16 |
| `-timeout` | `3s` | Drop a controller after this much silence |
| `-bt` | on | Accept phones over Bluetooth (Linux, needs `bluetoothd`) |
| `-dsu` | `127.0.0.1:26760` | DSU motion server for Cemu, empty to disable |
| `-log-level` | `info` | `debug`, `info`, `warn`, `error` |
| `-dry` | off | Log input instead of creating pads (implies `debug`) |

Test without a phone: `xpadlinkd -token abc &` then `go run ./cmd/xpadsim -token abc` in `server/`.

### Known gaps

- Linux only for virtual pads. macOS and Windows builds compile and pass tests but are untested on real machines.
- Motion is experimental. It reaches Cemu, but in the BOTW maze shrine the maze still flips upside down (tested on a phone without a gyroscope, [josuebrunel/xpadlink#32](https://github.com/josuebrunel/xpadlink/issues/32)). It is only wired to Cemu (DSU).
- Wi-Fi is LAN only with no encryption: the token only stops other people on the network from injecting input. Bluetooth needs pairing, and the link is encrypted by Bluetooth itself.
- Bluetooth is Linux only, and untested with more than one phone at once.
- Calibration covers physical controllers only. Relay mode uses the values saved for a controller's name, but you set them from the phone gamepad mode.
- Controllers in DirectInput mode that send numbered buttons are listed, but those buttons are not mapped.
- Relaying several controllers with Bluetooth as the link to the PC is untested.

## Differences from XPadLink

- Relay mode: separate state, player slot, rumble and hotplug for each controller. Upstream merges everything into one pad.
- [Protocol v2](docs/PROTOCOL.md#pad-packet-type-11-protocol-v2) adds a pad id to every packet. Protocol v1 still works, so the original app can connect to this server. This app's Relay mode needs this server.
- The server releases a pad's input when its packets stop, and gives returning controllers their old slot.
- The Android app has its own id, so it installs next to the original. The server keeps the name `xpadlinkd`, its config folder and its service, so it replaces the original one.

## Development

```sh
make help       # all targets
make test       # Go tests
make dry        # run the server without uinput
make sim4       # simulate a phone with 4 controllers against a running server
```

App tests, after `make app`: `cd app/xpadlink_app && flutter test`.

Check vibration without a game: connect the phone, then run `go run ./cmd/xpadrumble [/dev/input/eventX]` in `server/`.

- CI (`.github/workflows/ci.yml`): tests on Linux, macOS and Windows, and builds `xpadlinkd` with [GoReleaser](https://goreleaser.com). Pushing a `v*` tag publishes a release; the APK needs the signing secrets described in `.github/workflows/apk.yml`.
- Wire format: [docs/PROTOCOL.md](docs/PROTOCOL.md).
- `server/`: Go daemon (`proto`, `hub`, `bt`, `vpad`, `dsu`, `cmd/`).
- `app/lib/`: Flutter screens and links. Relay mode is `relay.dart` and `relay_screen.dart`.
- `app/kotlin/`: controllers (`RelayInput.kt`), sensors and channels (`MainActivity.kt`), Bluetooth (`BtLink.kt`). `app/setup.sh` copies it all into a generated Flutter project.

## License

[MIT](LICENSE). XPadLink is by Josue Kouka; the relay changes are by the XPadLink Relay contributors. The bundled fonts (Chakra Petch, Barlow, JetBrains Mono) are under the SIL Open Font License, see `app/assets/fonts/`.
