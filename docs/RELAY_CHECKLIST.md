# Relay mode hardware checklist

Start with two controllers, one USB and one Bluetooth. Add the rest once that works.

## Setup

- [ ] PC: `make build`, stop any older `xpadlinkd`, then run `server/xpadlinkd`. Note the token and address.
- [ ] PC: UDP 9777 is open in the firewall.
- [ ] Phone: enable wireless debugging, so the USB port is free for the hub: `adb pair <ip:port>`, then `adb connect <ip:port>`.
- [ ] Phone: `adb install -r xpadlink-relay.apk`. If the signature differs from the installed app, uninstall that one first (saved servers and calibration are lost).
- [ ] Keep a log open: `adb logcat -v time xpadlink:V flutter:V '*:S'`.

## 1. No controllers

- [ ] Enter the server and token, press **Relay**. It says RELAY CONNECTED, shows a ping, and lists no controllers.
- [ ] On the PC, `evtest` (Ctrl+C to leave the list) shows no `XPadLink` device: the phone takes no slot.
- [ ] A wrong token says "Wrong token".

## 2. Two controllers, one USB and one Bluetooth

- [ ] Set multi-mode controllers to Xbox (X-input) mode. Their phone game mode acts as a touchscreen.
- [ ] Plug in a controller through the hub. It appears as Player 1, tagged USB.
- [ ] Pair another one in Android settings, then return to the app. It appears as Player 2, tagged BT. A touchpad or motion sensor adds no players.
- [ ] `evtest` lists `XPadLink - Xbox Controller 1 (...)` and `XPadLink - Xbox Controller 2 (...)`.
- [ ] Run `evtest /dev/input/eventX` for each, in two terminals. For each controller, check every row, and that **the other terminal stays silent**:

| Input | Expect in evtest |
|-------|------------------|
| A, B, X, Y | `BTN_SOUTH`, `BTN_EAST`, `BTN_NORTH`, `BTN_WEST`, 1 then 0 |
| LB, RB | `BTN_TL`, `BTN_TR` |
| Select, Start, Guide | `BTN_SELECT`, `BTN_START`, `BTN_MODE` |
| Stick clicks | `BTN_THUMBL`, `BTN_THUMBR` |
| D-pad | `ABS_HAT0X`, `ABS_HAT0Y`: -1, 1, back to 0 |
| Left stick | `ABS_X`, `ABS_Y` to about ±32767, 0 at rest |
| Right stick | `ABS_RX`, `ABS_RY` to about ±32767, 0 at rest |
| Triggers | `ABS_Z`, `ABS_RZ`, 0 to 255 |

- [ ] Hold A on one and move a stick on the other: both register, nothing mixes.
- [ ] B, Back, Select, the D-pad and the sticks never leave or move the app.
- [ ] Swipe and click the touchpad of a PlayStation controller: nothing in the app is tapped.

## 3. Nothing sticks

While holding A and a stick on both controllers (watch both `evtest` windows):

- [ ] Pull down the notification shade: buttons go to 0, sticks to 0.
- [ ] Go to the home screen: same. Return to the app: input works and the players are unchanged.
- [ ] Unplug the USB controller: its device disappears, the other keeps working.
- [ ] Turn the phone's Wi-Fi off: input is released in under a second, and the pads disappear after about 3 seconds. Wi-Fi back on: both return with the same player numbers.

## 4. Hotplug and slots

- [ ] Unplug and replug the USB controller: it is Player 1 again.
- [ ] Turn the Bluetooth one off and on: it is Player 2 again.
- [ ] Unplug Player 1, connect a new controller, then replug the first. Note who gets which number.

## 5. Rumble

- [ ] In `server/`, run `go run ./cmd/xpadrumble /dev/input/eventX` for each virtual pad in turn. Only the matching controller shakes, never the phone. A controller whose motors Android can't drive stays still: check `vibrators=` in the log.

## 6. All controllers

- [ ] Connect all four controllers. Repeat the mixing test from step 2.
- [ ] Two identical controllers: unplug both, replug in the other order. Note whether they swap players.
- [ ] Any controller that is missing: look for the `not a pad` line in the log. If Android reports it as a mouse or keyboard, try its other modes (often Home + X or a mode switch).
- [ ] Play for 30 minutes dimmed, with the video stream running. Watch the ping, the phone's battery and heat.
- [ ] Turn the phone's screen off mid-game: input is expected to stop and release.
