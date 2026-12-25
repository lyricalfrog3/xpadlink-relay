import 'dart:async';
import 'dart:io';
import 'dart:math';

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart' show PlatformException;
import 'package:shared_preferences/shared_preferences.dart';

import 'calibration.dart';
import 'link.dart';
import 'log.dart';
import 'protocol.dart';

/// One physical controller, relayed to its own player slot.
class RelayPad {
  RelayPad({required this.id, required this.name, required this.transport});

  final int id; // pad id on the wire, stable per controller
  final String name;
  String transport; // usb, bluetooth or unknown

  final PadState state = PadState();
  PadCalibration cal = PadCalibration();

  /// Player slot, -1 until the server gave one.
  int slot = -1;
  bool joined = false;
  String? rejected;

  int _seq = 0;
  PadState _lastSent = PadState();
  DateTime _lastSend = _epoch, _lastHello = _epoch, _lastAck = _epoch;
}

final _epoch = DateTime.fromMillisecondsSinceEpoch(0);

/// Relays several controllers over one link (protocol v2). Each pad has its own
/// hello, slot and sequence. A change is sent at once, and the state is repeated
/// every 100 ms so a lost packet heals.
class RelayClient extends ChangeNotifier {
  RelayClient(this.clientId);

  static final _log = Log('relay');

  final int clientId;
  final Map<int, RelayPad> _pads = {}; // by pad id
  Iterable<RelayPad> get pads => _pads.values;

  /// The server answers us. True without any controller too: a probe checks the link.
  bool connected = false;
  int? rttMs;

  /// Why we are not connected, for the screen.
  String? problem;

  void Function(RelayPad pad, int strong, int weak, int ms)? onRumble;

  String _host = '', _token = '';
  int _port = 9777, _localPort = 0;
  bool get bluetooth => _host.startsWith('bt:');

  PadLink? _link;
  Timer? _timer, _reopenTimer;
  bool _disposed = false, _probePending = false;
  DateTime _started = _epoch, _lastProbe = _epoch, _lastAck = _epoch;

  void start(String host, int port, String token) {
    _log.i('starting, server=$host:$port');
    _host = host;
    _port = port;
    _token = token;
    _started = DateTime.now();
    _open();
    _timer = Timer.periodic(const Duration(milliseconds: 20), (_) => _tick());
  }

  /// Opens the link, and keeps trying: the phone may still be joining the Wi-Fi.
  Future<void> _open() async {
    PadLink? l;
    try {
      if (bluetooth) {
        l = BtLink(_host.substring(3));
      } else {
        final addrs = await InternetAddress.lookup(_host, type: InternetAddressType.IPv4);
        l = UdpLink(addrs.first, _port, _localPort);
      }
      final link = l;
      var dead = false; // it can close before open() returns
      link
        ..onPacket = ((b) => _onPacket(link, b))
        ..onBroken = ((why) {
          dead = true;
          _broken(link, why);
        });
      await link.open();
      if (_disposed) return link.close();
      if (dead) throw const SocketException('closed while connecting');
      if (link is UdpLink) _localPort = link.localPort;
      _link = link;
      _lastProbe = _epoch; // say hello right away
      for (final p in pads) {
        p._lastHello = _epoch;
      }
    } catch (e) {
      _log.e('link open failed', e);
      if (_disposed) return;
      if (e is PlatformException && e.code == 'permission') {
        return _setProblem('Bluetooth permission denied'); // retrying would ask again and again
      }
      _setProblem('Cannot reach the server');
      _retry();
    }
  }

  void _retry() {
    _reopenTimer?.cancel();
    _reopenTimer = Timer(const Duration(seconds: 1), _open);
  }

  void _broken(PadLink l, String why) {
    if (_disposed || !identical(l, _link)) return;
    _log.w('link $why, reopening');
    _link = null;
    l.close();
    _setConnected(false);
    _retry();
  }

  RelayPad addPad(int id, String name, String transport) {
    final p = RelayPad(id: id, name: name, transport: transport);
    _pads[id] = p;
    _log.i('pad $id added: $name ($transport)');
    if (_link != null) _hello(p, DateTime.now());
    notifyListeners();
    return p;
  }

  void removePad(RelayPad p) {
    if (_pads.remove(p.id) == null) return;
    _log.i('pad ${p.id} removed: ${p.name}');
    _bye(p);
    notifyListeners();
  }

  /// Call after changing [RelayPad.state]: sends it now if it is new.
  void push(RelayPad p) {
    if (p.joined && !p.state.sameAs(p._lastSent)) _sendState(p, DateTime.now());
  }

  /// Lets go of every button and centres every axis, so nothing sticks.
  void releaseAll() {
    for (final p in pads) {
      p.state.copyFrom(PadState());
      push(p);
    }
  }

  void _bye(RelayPad p) {
    p.state.copyFrom(PadState());
    if (p.joined) _sendState(p, DateTime.now());
    // Twice, as a lost bye leaves the virtual pad up until the server times it out.
    _send(p.id, encodeBye());
    _send(p.id, encodeBye());
  }

  void _hello(RelayPad p, DateTime now) {
    p._lastHello = now;
    _send(p.id, encodeHello(_token, p.name));
  }

  void _sendState(RelayPad p, DateTime now) {
    _send(p.id, encodeState(p._seq++, p.state));
    p._lastSent = p.state.clone();
    p._lastSend = now;
  }

  void _tick() {
    final now = DateTime.now();
    if (_link != null && _msSince(_lastProbe, now) >= 1000) {
      _lastProbe = now;
      _probePending = true;
      _send(kPadProbe, encodeHello(_token, 'relay'));
    }
    if (connected && _msSince(_lastAck, now) > 3000) _setConnected(false);
    if (!connected && problem == null && _msSince(_started, now) > 3000) {
      _setProblem('No answer. Is xpadlinkd running and up to date?');
    }
    for (final p in pads) {
      if (_link != null && _msSince(p._lastHello, now) >= 1000) _hello(p, now);
      if (p.joined && _msSince(p._lastAck, now) > 3000) {
        p.joined = false;
        notifyListeners();
      }
      if (p.joined && _msSince(p._lastSend, now) >= 100) _sendState(p, now);
    }
  }

  int _msSince(DateTime t, DateTime now) => now.difference(t).inMilliseconds;

  void _onPacket(PadLink l, Uint8List b) {
    if (_disposed || !identical(l, _link)) return;
    final w = parsePad(b);
    if (w == null || w.client != clientId) return;
    final m = w.inner;
    final p = _pads[w.pad];
    final now = DateTime.now();
    switch (m[1]) {
      case kAck when m.length >= 3:
        _lastAck = now;
        if (w.pad == kPadProbe) {
          if (_probePending) {
            _probePending = false;
            rttMs = _msSince(_lastProbe, now);
            problem = null;
            connected = true;
            notifyListeners();
          }
        } else if (p != null) {
          p._lastAck = now;
          if (p.joined && p.slot == m[2]) return;
          p.slot = m[2];
          p.joined = true;
          p.rejected = null;
          _log.i('pad ${p.id} (${p.name}) is player ${p.slot + 1}');
          _sendState(p, now);
          notifyListeners();
        }
      case kNeedHello:
        // The server forgot this pad (restart or timeout).
        if (p == null) return;
        p.joined = false;
        _hello(p, now);
        notifyListeners();
      case kReject when m.length >= 3:
        if (p != null) p.joined = false;
        if (m[2] == kRejectFull && p != null) {
          p.rejected = 'Server full';
          notifyListeners();
        } else {
          _setConnected(false);
          _setProblem(switch (m[2]) {
            kRejectBadToken => 'Wrong token',
            kRejectVersion => 'Server speaks another version: update the app or xpadlinkd',
            _ => 'Rejected by server',
          });
        }
      case kRumble:
        final r = parseRumble(m);
        if (r != null && p != null) onRumble?.call(p, r.strong, r.weak, r.ms);
    }
  }

  void _send(int pad, Uint8List inner) {
    final l = _link;
    if (l == null) return; // reopening
    try {
      if (!l.send(encodePad(pad, clientId, inner))) _log.e('send dropped');
    } catch (e) {
      _log.e('send failed', e);
      _broken(l, 'send failed');
    }
  }

  void _setConnected(bool v) {
    if (connected == v) return;
    _log.i(v ? 'connected' : 'disconnected');
    connected = v;
    if (!v) {
      rttMs = null;
      _started = DateTime.now(); // gives the reconnect 3 s before it is a problem
      for (final p in pads) {
        p.joined = false;
      }
    }
    if (!_disposed) notifyListeners();
  }

  void _setProblem(String why) {
    if (problem == why) return;
    problem = why;
    _log.w(why);
    if (!_disposed) notifyListeners();
  }

  @override
  void dispose() {
    _disposed = true;
    for (final p in pads) {
      _bye(p);
    }
    _timer?.cancel();
    _reopenTimer?.cancel();
    _link?.close();
    super.dispose();
  }
}

/// Picks the pad id of a controller. [keys] holds the Android descriptor for each
/// id, so a controller that comes back gets the same id, and so its old slot. Twins
/// that share a descriptor are told apart with a suffix. Returns -1 if all are in use.
int padIdFor(List<String> keys, String key, Set<int> inUse) {
  var k = key;
  for (var n = 2; inUse.contains(keys.indexOf(k)); n++) {
    k = '$key#$n';
  }
  final known = keys.indexOf(k);
  if (known >= 0) return known;
  if (keys.length < kMaxPadIds) {
    keys.add(k);
    return keys.length - 1;
  }
  for (var i = 0; i < keys.length; i++) {
    if (!inUse.contains(i)) {
      keys[i] = k;
      return i;
    }
  }
  return -1;
}

/// The random id of this install and the known controllers.
class RelayStore {
  static const _clientKey = 'relay.client', _padsKey = 'relay.pads';

  Future<({int client, List<String> pads})> load() async {
    final p = await SharedPreferences.getInstance();
    var client = p.getInt(_clientKey);
    if (client == null) {
      client = Random.secure().nextInt(1 << 32);
      await p.setInt(_clientKey, client);
    }
    return (client: client, pads: List.of(p.getStringList(_padsKey) ?? const <String>[]));
  }

  Future<void> savePads(List<String> keys) async =>
      (await SharedPreferences.getInstance()).setStringList(_padsKey, keys);
}
