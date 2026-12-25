import 'dart:io';
import 'dart:typed_data';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:xpadlink/protocol.dart';
import 'package:xpadlink/relay.dart';
import 'package:xpadlink/relay_screen.dart';

/// A tiny xpadlinkd: one slot per pad id, over real loopback UDP.
class FakeServer {
  late RawDatagramSocket sock;
  final slots = <int, int>{};
  final got = <({int pad, int type, Uint8List inner})>[];
  int reject = 0, clientId = 0;
  Datagram? last;

  Future<void> start() async {
    sock = await RawDatagramSocket.bind(InternetAddress.loopbackIPv4, 0);
    sock.listen((e) {
      if (e != RawSocketEvent.read) return;
      for (var d = sock.receive(); d != null; d = sock.receive()) {
        last = d;
        final w = parsePad(d.data)!;
        clientId = w.client;
        got.add((pad: w.pad, type: w.inner[1], inner: w.inner));
        if (w.inner[1] != kHello) continue;
        reply(w.pad, reject != 0
            ? [kMagic, kReject, reject]
            : [kMagic, kAck, w.pad == kPadProbe ? 0xFF : slots.putIfAbsent(w.pad, () => slots.length)]);
      }
    });
  }

  void reply(int pad, List<int> inner) =>
      sock.send(encodePad(pad, clientId, Uint8List.fromList(inner)), last!.address, last!.port);

  Iterable<Uint8List> states(int pad) =>
      got.where((g) => g.pad == pad && g.type == kState).map((g) => g.inner);
}

int buttonsOf(Uint8List state) => ByteData.sublistView(state).getUint32(4, Endian.little);

Future<void> until(bool Function() ok) async {
  for (var i = 0; i < 300 && !ok(); i++) {
    await Future<void>.delayed(const Duration(milliseconds: 10));
  }
  expect(ok(), isTrue, reason: 'timed out');
}

void main() {
  test('pad envelope matches the documented bytes', () {
    final b = encodePad(3, 0xDDCCBBAA, encodeBye());
    expect(b, [0xA7, 11, 2, 3, 0xAA, 0xBB, 0xCC, 0xDD, 0xA7, 5]);
    final w = parsePad(b)!;
    expect((w.pad, w.client), (3, 0xDDCCBBAA));
    expect(w.inner, encodeBye());
    expect(parsePad(b.sublist(0, 9)), isNull);
    expect(parsePad(Uint8List.fromList([...b]..[2] = 9)), isNull);
  });

  test('a controller keeps its pad id, twins and newcomers get their own', () {
    final keys = <String>[];
    expect(padIdFor(keys, 'g6', {}), 0);
    expect(padIdFor(keys, 'g6', {0}), 1); // same descriptor at the same time
    expect(padIdFor(keys, 'ds4', {0, 1}), 2);
    expect(padIdFor(keys, 'g6', {1, 2}), 0); // came back
    expect(padIdFor(keys, 'g6', {0, 2}), 1);
  });

  test('a full id table reuses only ids that are not in use', () {
    final keys = [for (var i = 0; i < kMaxPadIds; i++) 'k$i'];
    expect(padIdFor(keys, 'new', {0, 1}), 2);
    expect(padIdFor(keys, 'more', {for (var i = 0; i < kMaxPadIds; i++) i}), -1);
  });

  group('client', () {
    late FakeServer server;
    late RelayClient client;
    var alive = false;

    setUp(() async {
      server = FakeServer();
      await server.start();
      client = RelayClient(77);
      alive = true;
    });
    tearDown(() {
      if (alive) client.dispose();
      server.sock.close();
    });

    void start() => client.start('127.0.0.1', server.sock.port, 'abc');

    test('probes the link without any controller', () async {
      start();
      await until(() => client.connected);
      expect(client.rttMs, isNotNull);
      expect(server.slots, isEmpty);
    });

    test('4 pads keep separate slots and input, and a change is sent at once', () async {
      start();
      final pads = [for (var i = 0; i < 4; i++) client.addPad(i, 'pad$i', 'usb')];
      await until(() => pads.every((p) => p.joined));
      expect({for (final p in pads) p.slot}, {0, 1, 2, 3});
      for (final p in pads) {
        p.state.buttons = 1 << p.id;
        client.push(p);
      }
      // Well under the 100 ms refresh, so this is the immediate send.
      await Future<void>.delayed(const Duration(milliseconds: 30));
      for (final p in pads) {
        expect(buttonsOf(server.states(p.id).last), 1 << p.id);
      }
    });

    test('state repeats while held, so a lost packet heals', () async {
      start();
      final p = client.addPad(0, 'a', 'usb');
      await until(() => p.joined);
      p.state.buttons = 1;
      client.push(p);
      await until(() => server.states(0).any((s) => buttonsOf(s) == 1));
      server.got.clear();
      await until(() => server.states(0).length >= 3);
      expect(server.states(0).every((s) => buttonsOf(s) == 1), isTrue);
    });

    test('removing one pad releases it, says bye and leaves the other', () async {
      start();
      final a = client.addPad(0, 'a', 'usb'), b = client.addPad(1, 'b', 'bluetooth');
      await until(() => a.joined && b.joined);
      a.state.buttons = b.state.buttons = 3;
      client..push(a)..push(b);
      client.removePad(a);
      await until(() => server.got.any((g) => g.pad == 0 && g.type == kBye));
      expect(buttonsOf(server.states(0).last), 0);
      server.got.clear();
      await until(() => server.states(1).isNotEmpty);
      expect(buttonsOf(server.states(1).last), 3);
      expect(server.got.where((g) => g.pad == 0), isEmpty);
    });

    test('releaseAll neutralises every pad', () async {
      start();
      final pads = [client.addPad(0, 'a', 'usb'), client.addPad(1, 'b', 'usb')];
      await until(() => pads.every((p) => p.joined));
      for (final p in pads) {
        p.state..buttons = 9..lx = 32767..rt = 255;
        client.push(p);
      }
      client.releaseAll();
      await Future<void>.delayed(const Duration(milliseconds: 30));
      for (final p in pads) {
        expect(server.states(p.id).last.sublist(4), List.filled(14, 0));
      }
    });

    test('rumble reaches only its pad, need-hello rejoins only its pad', () async {
      start();
      final a = client.addPad(0, 'a', 'usb'), b = client.addPad(1, 'b', 'usb');
      await until(() => a.joined && b.joined);
      final rumbled = <(RelayPad, int, int, int)>[];
      client.onRumble = (p, s, w, ms) => rumbled.add((p, s, w, ms));
      server.reply(1, [kMagic, kRumble, 1, 0, 2, 0, 3, 0]);
      await until(() => rumbled.isNotEmpty);
      expect(rumbled, [(b, 1, 2, 3)]);
      var drops = 0;
      client.addListener(() {
        expect(a.joined, isTrue);
        if (!b.joined) drops++;
      });
      server.reply(1, [kMagic, kNeedHello]);
      await until(() => drops > 0 && b.joined);
    });

    test('shows a wrong token and a version mismatch', () async {
      server.reject = kRejectBadToken;
      start();
      await until(() => client.problem == 'Wrong token');
      expect(client.connected, isFalse);
      server.reject = kRejectVersion;
      await until(() => client.problem!.contains('version'));
    });

    test('dispose releases and says bye for every pad', () async {
      start();
      final pads = [client.addPad(0, 'a', 'usb'), client.addPad(1, 'b', 'usb')];
      await until(() => pads.every((p) => p.joined));
      client.dispose();
      alive = false;
      await until(() => {for (final g in server.got) if (g.type == kBye) g.pad}.length == 2);
    });
  });

  testWidgets('tile shows name, link, player and pressed buttons', (tester) async {
    final pad = RelayPad(id: 0, name: 'G6', transport: 'bluetooth')
      ..slot = 1
      ..joined = true
      ..state.buttons = Btn.a | Btn.start;
    await tester.pumpWidget(MaterialApp(
        home: Center(child: SizedBox(width: 640, child: Material(child: RelayPadTile(pad))))));
    expect(find.text('G6'), findsOneWidget);
    expect(find.text('PLAYER 2'), findsOneWidget);
    expect(find.text('BT'), findsOneWidget);
    expect(find.text('A START'), findsOneWidget);
  });
}
