import 'package:flutter/services.dart';

// One shared stream per platform channel. A channel has a single handler, so a
// second receiveBroadcastStream() would take the events away from the first.

/// Merged state of the physical pads, outside relay mode.
final padEvents = const EventChannel('xpadlink/gamepad').receiveBroadcastStream();

/// The phone's gyro and accelerometer.
final motionEvents = const EventChannel('xpadlink/motion').receiveBroadcastStream();
