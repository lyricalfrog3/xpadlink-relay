import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:xpadlink/channels.dart';
import 'package:xpadlink/client.dart';
import 'package:xpadlink/link.dart';
import 'package:xpadlink/main.dart';
import 'package:xpadlink/protocol.dart';
import 'package:xpadlink/relay.dart';

Future<void> ms(int n) => Future<void>.delayed(Duration(milliseconds: n));

void main() {
  final messenger = TestWidgetsFlutterBinding.ensureInitialized().defaultBinaryMessenger;

  group('phone gamepad client', () {
    late RawDatagramSocket server;
    final got = <Datagram>[];

    setUp(() async {
      got.clear();
      server = await RawDatagramSocket.bind(InternetAddress.loopbackIPv4, 0);
      server.listen((_) {
        for (var d = server.receive(); d != null; d = server.receive()) {
          got.add(d);
        }
      });
    });
    tearDown(() => server.close());

    test('leaving while it connects leaves nothing running', () async {
      final c = PadClient();
      final started = c.start('127.0.0.1', server.port, 'abc', 'p');
      c.dispose();
      await started;
      await ms(200);
      expect(got, isEmpty);
    });

    test('ignores packets that are not from the server', () async {
      final c = PadClient();
      await c.start('127.0.0.1', server.port, 'abc', 'p');
      while (got.isEmpty) {
        await ms(5);
      }
      final ack = [kMagic, kAck, 3];
      final stranger = await RawDatagramSocket.bind(InternetAddress.loopbackIPv4, 0);
      stranger.send(ack, got.first.address, got.first.port);
      await ms(50);
      expect(c.connected, isFalse);
      server.send(ack, got.first.address, got.first.port);
      await ms(50);
      expect((c.connected, c.slot), (true, 3));
      stranger.close();
      c.dispose();
    });
  });

  group('bluetooth link', () {
    const method = MethodChannel('xpadlink/bt');
    final calls = <String>[];
    Future<Object?> Function() connect = () async => null;
    MockStreamHandlerEventSink? rx;

    setUp(() {
      calls.clear();
      messenger.setMockMethodCallHandler(method, (c) async {
        calls.add(c.method);
        return c.method == 'connect' ? connect() : null;
      });
      messenger.setMockStreamHandler(const EventChannel('xpadlink/bt/rx'),
          MockStreamHandler.inline(onListen: (_, s) {
          rx = s;
        }, onCancel: (_) {
          rx = null;
        }));
    });

    BtLink link(List<Uint8List> got) => BtLink('AA')
      ..onPacket = got.add
      ..onBroken = ((_) {});

    test('an old link that ends late leaves the new one alone', () async {
      connect = () async => null;
      final a = link([]);
      await a.open();
      final got = <Uint8List>[];
      final b = link(got);
      await b.open();
      a.close();
      await ms(10);
      expect(calls, isNot(contains('close')));
      rx!.success(Uint8List.fromList([1, 2]));
      await ms(10);
      expect(got, hasLength(1));
      b.close();
      await ms(10);
      expect(calls.last, 'close');
    });

    test('relay retries when the link closes before connect returns', () async {
      connect = () async {
        rx!.success('closed');
        await ms(20);
        return null;
      };
      final c = RelayClient(1)..start('bt:AA', 0, 'abc');
      await ms(1300);
      expect(calls.where((m) => m == 'connect').length, 2);
      c.dispose();
    });

    test('relay does not ask again after a denied permission', () async {
      connect = () async => throw PlatformException(code: 'permission');
      final c = RelayClient(1)..start('bt:AA', 0, 'abc');
      await ms(1300);
      expect(calls.where((m) => m == 'connect').length, 1);
      expect(c.problem, contains('permission'));
      c.dispose();
    });
  });

  test('two screens can listen to the pad at once', () async {
    MockStreamHandlerEventSink? sink;
    messenger.setMockStreamHandler(const EventChannel('xpadlink/gamepad'),
        MockStreamHandler.inline(onListen: (_, s) {
          sink = s;
        }, onCancel: (_) {
          sink = null;
        }));
    final first = <dynamic>[], second = <dynamic>[];
    final a = padEvents.listen(first.add), b = padEvents.listen(second.add);
    await ms(10);
    sink!.success(1);
    await ms(10);
    await b.cancel(); // closing Calibration
    sink!.success(2);
    await ms(10);
    await a.cancel();
    expect(first, [1, 2]);
    expect(second, [1]);
  });

  testWidgets('phone gamepad mode lets go when the app loses focus', (tester) async {
    tester.view.physicalSize = const Size(900, 420);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    SharedPreferences.setMockInitialValues({});
    MockStreamHandlerEventSink? sink;
    messenger.setMockStreamHandler(const EventChannel('xpadlink/gamepad'),
        MockStreamHandler.inline(onListen: (_, s) {
          sink = s;
        }));
    messenger.setMockStreamHandler(
        const EventChannel('xpadlink/motion'), MockStreamHandler.inline(onListen: (_, _) {}));
    messenger.setMockMethodCallHandler(const MethodChannel('xpadlink/rumble'), (_) async => null);
    await tester.pumpWidget(const MaterialApp(
        home: ControllerScreen(host: '127.0.0.1', port: 9, token: 'x', name: 'p')));
    await tester.pump();
    sink!.success({'name': 'pad', 'buttons': 1, 'lx': 32767, 'ly': 0, 'rx': 0, 'ry': 0, 'lt': 0, 'rt': 9});
    await tester.pump(const Duration(milliseconds: 300));
    await tester.pump(const Duration(milliseconds: 300));
    expect(find.text('RT 9'), findsOneWidget);
    tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.inactive);
    await tester.pump(const Duration(milliseconds: 200));
    expect(find.text('RT 0'), findsOneWidget);
    expect(find.text('LX +0.00'), findsOneWidget);
    tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.resumed);
    await tester.pumpWidget(const SizedBox());
    await tester.pump(const Duration(seconds: 1));
  });
}
