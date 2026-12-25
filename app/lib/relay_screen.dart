import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import 'calibration.dart';
import 'log.dart';
import 'protocol.dart';
import 'relay.dart';
import 'theme.dart';

/// The main screen: relays every controller on this phone, one player each. The
/// phone itself takes no slot and has no touch controls here.
class RelayScreen extends StatefulWidget {
  const RelayScreen({super.key, required this.host, required this.port, required this.token});

  final String host, token;
  final int port;

  @override
  State<RelayScreen> createState() => _RelayScreenState();
}

class _RelayScreenState extends State<RelayScreen> {
  static const _events = EventChannel('xpadlink/relay/events');
  static const _method = MethodChannel('xpadlink/relay');
  static final _log = Log('relay-ui');

  final _store = RelayStore();
  final _calStore = CalibrationStore();
  RelayClient? _client;
  List<String> _keys = [];
  final Map<int, RelayPad> _byDevice = {}; // Android device id to pad
  final Map<int, String> _skipped = {}; // devices Android doesn't report as a gamepad
  StreamSubscription<dynamic>? _sub;
  Timer? _readout; // refreshes the live input
  bool _paused = false, _dim = false;

  @override
  void initState() {
    super.initState();
    SystemChrome.setEnabledSystemUIMode(SystemUiMode.immersiveSticky);
    _start();
    _readout = Timer.periodic(const Duration(milliseconds: 80), (_) {
      if (mounted && !_dim && _byDevice.isNotEmpty) setState(() {});
    });
  }

  Future<void> _start() async {
    final saved = await _store.load();
    if (!mounted) return;
    _keys = saved.pads;
    final c = RelayClient(saved.client)
      ..addListener(() => setState(() {}))
      ..onRumble = _onRumble
      ..start(widget.host, widget.port, widget.token);
    setState(() => _client = c);
    _sub = _events.receiveBroadcastStream().listen((e) => _onEvent(c, e as Map),
        onError: (Object e) => _log.e('relay channel error', e));
  }

  void _onEvent(RelayClient c, Map e) {
    final id = e['id'] as int? ?? -1;
    switch (e['type']) {
      case 'add':
        _remove(c, id);
        _skipped.remove(id);
        final padId = padIdFor(_keys, e['key'] as String, {for (final p in _byDevice.values) p.id});
        if (padId < 0) return _log.w('too many controllers, ignoring ${e['name']}');
        _store.savePads(_keys);
        final p = c.addPad(padId, e['name'] as String, e['transport'] as String);
        _byDevice[id] = p;
        _calStore.loadPad(p.name).then((cal) => p.cal = cal);
      case 'remove':
        _remove(c, id);
        setState(() => _skipped.remove(id));
      case 'skipped':
        setState(() => _skipped[id] = '${e['name']} is acting as a ${e['mode']}, not a gamepad. '
            'If it is a controller, switch it to Xbox (X-input) mode and pair it again.');
      case 'transport':
        _byDevice[id]?.transport = e['transport'] as String;
      case 'state':
        final p = _byDevice[id];
        if (p == null) return;
        p.state
          ..buttons = e['buttons'] as int
          ..lx = p.cal.lx(e['lx'] as int)
          ..ly = p.cal.ly(e['ly'] as int)
          ..rx = p.cal.rx(e['rx'] as int)
          ..ry = p.cal.ry(e['ry'] as int)
          ..lt = p.cal.lt(e['lt'] as int)
          ..rt = p.cal.rt(e['rt'] as int);
        c.push(p);
      case 'pause':
        c.releaseAll();
        setState(() => _paused = true);
      case 'resume':
        setState(() => _paused = false);
    }
  }

  void _remove(RelayClient c, int deviceId) {
    final p = _byDevice.remove(deviceId);
    if (p != null) c.removePad(p);
  }

  void _onRumble(RelayPad pad, int strong, int weak, int ms) {
    for (final e in _byDevice.entries) {
      if (identical(e.value, pad)) {
        _call('rumble', {'id': e.key, 'strong': strong, 'weak': weak, 'ms': ms});
      }
    }
  }

  void _setDim(bool on) {
    setState(() => _dim = on);
    _call('dim', {'on': on});
  }

  void _call(String method, Map<String, Object> args) {
    _method.invokeMethod<void>(method, args).catchError((Object e) => _log.e('$method failed', e));
  }

  @override
  void dispose() {
    _readout?.cancel();
    _sub?.cancel(); // also stops rumble and restores the brightness
    _client?.dispose();
    SystemChrome.setEnabledSystemUIMode(SystemUiMode.edgeToEdge);
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    // Only the on-screen button leaves, so a stray Back can't drop every player.
    return PopScope(
      canPop: false,
      child: Scaffold(
        backgroundColor: C.bg,
        body: Stack(children: [
          ConsoleBackdrop(
            child: SafeArea(
              child: Padding(
                padding: const EdgeInsets.fromLTRB(12, 8, 12, 0),
                child: Column(children: [_bar(), const SizedBox(height: 10), Expanded(child: _list())]),
              ),
            ),
          ),
          if (_dim)
            Positioned.fill(
              child: GestureDetector(
                behavior: HitTestBehavior.opaque,
                onTap: () => _setDim(false),
                child: ColoredBox(
                  color: Colors.black,
                  child: Center(child: Text('RELAYING · TAP TO WAKE', style: mono(11, color: C.line))),
                ),
              ),
            ),
        ]),
      ),
    );
  }

  Widget _bar() {
    final c = _client;
    final up = c?.connected ?? false;
    final problem = c?.problem;
    return Row(children: [
      ExitButton(onPressed: () => Navigator.of(context).pop()),
      const SizedBox(width: 14),
      Expanded(
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, mainAxisSize: MainAxisSize.min, children: [
          Text(up ? 'RELAY CONNECTED' : (problem != null ? 'NOT CONNECTED' : 'CONNECTING'),
              style: display(15, spacing: 1.8)),
          if (!up && problem != null)
            Eyebrow(problem, color: C.b)
          else if (_paused)
            const Eyebrow('Paused: Android sends input to the focused app only', color: C.y)
          else
            Eyebrow('${widget.host} · ${_byDevice.length} controller${_byDevice.length == 1 ? '' : 's'}'),
        ]),
      ),
      if (up) LinkChip(bluetooth: c!.bluetooth, rttMs: c.rttMs),
      const SizedBox(width: 12),
      BarButton(icon: Icons.brightness_low, tooltip: 'Dim the screen', onPressed: () => _setDim(true)),
    ]);
  }

  Widget _list() {
    final pads = _byDevice.values.toList();
    final skipped = _skipped.values.toList();
    if (pads.isEmpty && skipped.isEmpty) {
      return Center(
        child: Text('Plug in a controller over USB, or pair one in the Android Bluetooth settings.',
            textAlign: TextAlign.center, style: const TextStyle(color: C.mute)),
      );
    }
    return ListView.separated(
      padding: const EdgeInsets.only(bottom: 12),
      itemCount: pads.length + skipped.length,
      separatorBuilder: (_, _) => const SizedBox(height: 8),
      itemBuilder: (_, i) => i < pads.length
          ? RelayPadTile(pads[i])
          : Padding(
              padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 6),
              child: Text(skipped[i - pads.length], style: const TextStyle(color: C.y)),
            ),
    );
  }
}

/// One controller: player, name, USB or Bluetooth, and what it is sending.
class RelayPadTile extends StatelessWidget {
  const RelayPadTile(this.pad, {super.key});

  final RelayPad pad;

  static const _names = [
    'A', 'B', 'X', 'Y', 'LB', 'RB', 'BACK', 'START', 'GUIDE', 'L3', 'R3', 'UP', 'DOWN', 'LEFT', 'RIGHT', //
  ];

  @override
  Widget build(BuildContext context) {
    final s = pad.state;
    final active = !s.sameAs(PadState());
    final pressed = [
      for (var i = 0; i < _names.length; i++)
        if (s.buttons & (1 << i) != 0) _names[i],
    ].join(' ');
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 9),
      decoration: BoxDecoration(
        color: C.panel,
        borderRadius: BorderRadius.circular(14),
        border: Border.all(color: active ? C.lime : C.line),
      ),
      child: Row(children: [
        RingOfLight(slot: pad.slot, live: pad.joined),
        const SizedBox(width: 12),
        Expanded(
          child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Text(pad.name,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: display(15, spacing: .2, w: FontWeight.w600)),
            pad.rejected != null
                ? Eyebrow(pad.rejected!, color: C.b)
                : Eyebrow(pad.joined ? 'Player ${pad.slot + 1}' : 'Joining'),
          ]),
        ),
        SizedBox(
          width: 130,
          child: Text(pressed,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              textAlign: TextAlign.right,
              style: mono(11, color: C.lime)),
        ),
        const SizedBox(width: 12),
        CustomPaint(size: const Size(104, 36), painter: _InputPainter(s.clone())),
        const SizedBox(width: 12),
        SizedBox(
          width: 44,
          child: Center(
            child: switch (pad.transport) {
              'usb' => const Tag('USB'),
              'bluetooth' => const Tag('BT', color: C.violetSoft),
              _ => const Tag('?', color: C.mute),
            },
          ),
        ),
      ]),
    );
  }
}

/// Trigger, stick, stick, trigger.
class _InputPainter extends CustomPainter {
  _InputPainter(this.s);

  final PadState s;

  @override
  void paint(Canvas canvas, Size size) {
    final ground = Paint()..color = C.line;
    final live = Paint()..color = C.lime;
    final h = size.height;
    void trigger(double x, int v) {
      canvas.drawRect(Rect.fromLTWH(x, 0, 6, h), ground);
      canvas.drawRect(Rect.fromLTWH(x, h * (1 - v / 255), 6, h * v / 255), live);
    }

    void stick(double x, int dx, int dy) {
      final o = Offset(x, h / 2);
      canvas.drawCircle(o, h / 2, ground);
      canvas.drawCircle(o + Offset(dx / 32767, dy / 32767) * (h / 2 - 5), 4.5,
          dx == 0 && dy == 0 ? (Paint()..color = C.mute) : live);
    }

    trigger(0, s.lt);
    stick(10 + h / 2, s.lx, s.ly);
    stick(size.width - 10 - h / 2, s.rx, s.ry);
    trigger(size.width - 6, s.rt);
  }

  @override
  bool shouldRepaint(_InputPainter old) => !old.s.sameAs(s);
}
