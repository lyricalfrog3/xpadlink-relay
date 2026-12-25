package com.example.xpadlink

import android.content.Context
import android.hardware.usb.UsbManager
import android.os.Build
import android.util.Log
import android.view.InputDevice
import android.view.KeyEvent
import android.view.MotionEvent
import android.view.WindowManager
import io.flutter.plugin.common.EventChannel
import kotlin.math.max

internal fun isPad(source: Int) =
    (source and InputDevice.SOURCE_GAMEPAD) == InputDevice.SOURCE_GAMEPAD ||
        (source and InputDevice.SOURCE_JOYSTICK) == InputDevice.SOURCE_JOYSTICK

/** Buttons, sticks and triggers of one pad (or of all pads merged, outside relay mode). */
internal class PadInput {
    private var faceBits = 0
    private var keyDpad = 0
    private var hatDpad = 0
    private var lx = 0f
    private var ly = 0f
    private var rx = 0f
    private var ry = 0f
    private var ltAxis = 0f
    private var rtAxis = 0f
    private var ltKey = false
    private var rtKey = false
    private var ltHasAxis = false
    private var rtHasAxis = false

    /** Tells up front which triggers are analog, so a first L2/R2 key can't read as a full pull. */
    fun analogTriggers(lt: Boolean, rt: Boolean) {
        ltHasAxis = lt
        rtHasAxis = rt
    }

    fun reset() {
        faceBits = 0
        keyDpad = 0
        hatDpad = 0
        lx = 0f
        ly = 0f
        rx = 0f
        ry = 0f
        ltAxis = 0f
        rtAxis = 0f
        ltKey = false
        rtKey = false
    }

    /** Applies a key; false if it is not mapped. D-pad and L2/R2 keys count only from a pad. */
    fun key(code: Int, down: Boolean, pad: Boolean): Boolean {
        val face = faceBit(code)
        val dpad = if (pad) dpadBit(code) else 0
        when {
            face != 0 -> faceBits = setBit(faceBits, face, down)
            dpad != 0 -> keyDpad = setBit(keyDpad, dpad, down)
            pad && code == KeyEvent.KEYCODE_BUTTON_L2 -> ltKey = down
            pad && code == KeyEvent.KEYCODE_BUTTON_R2 -> rtKey = down
            else -> return false
        }
        return true
    }

    fun motion(e: MotionEvent, rightOnRxRy: Boolean = false) {
        lx = e.getAxisValue(MotionEvent.AXIS_X)
        ly = e.getAxisValue(MotionEvent.AXIS_Y)
        // Xbox and PS4 pads on Android: right stick is Z/RZ, triggers are LTRIGGER/RTRIGGER.
        rx = e.getAxisValue(if (rightOnRxRy) MotionEvent.AXIS_RX else MotionEvent.AXIS_Z)
        ry = e.getAxisValue(if (rightOnRxRy) MotionEvent.AXIS_RY else MotionEvent.AXIS_RZ)
        ltAxis = max(e.getAxisValue(MotionEvent.AXIS_LTRIGGER), e.getAxisValue(MotionEvent.AXIS_BRAKE))
        rtAxis = max(e.getAxisValue(MotionEvent.AXIS_RTRIGGER), e.getAxisValue(MotionEvent.AXIS_GAS))
        ltHasAxis = hasAxis(e, MotionEvent.AXIS_LTRIGGER, MotionEvent.AXIS_BRAKE)
        rtHasAxis = hasAxis(e, MotionEvent.AXIS_RTRIGGER, MotionEvent.AXIS_GAS)

        val hx = e.getAxisValue(MotionEvent.AXIS_HAT_X)
        val hy = e.getAxisValue(MotionEvent.AXIS_HAT_Y)
        hatDpad = (if (hy < -0.5f) Btn.D_UP else 0) or
            (if (hy > 0.5f) Btn.D_DOWN else 0) or
            (if (hx < -0.5f) Btn.D_LEFT else 0) or
            (if (hx > 0.5f) Btn.D_RIGHT else 0)
    }

    /** The values as both event channels send them. */
    fun state(): Map<String, Int> = mapOf(
        "buttons" to (faceBits or keyDpad or hatDpad),
        "lx" to i16(lx),
        "ly" to i16(ly),
        "rx" to i16(rx),
        "ry" to i16(ry),
        "lt" to trigger(ltAxis, ltKey, ltHasAxis),
        "rt" to trigger(rtAxis, rtKey, rtHasAxis),
    )

    private fun faceBit(code: Int): Int = when (code) {
        KeyEvent.KEYCODE_BUTTON_A -> Btn.A
        KeyEvent.KEYCODE_BUTTON_B -> Btn.B
        KeyEvent.KEYCODE_BUTTON_X -> Btn.X
        KeyEvent.KEYCODE_BUTTON_Y -> Btn.Y
        KeyEvent.KEYCODE_BUTTON_L1 -> Btn.LB
        KeyEvent.KEYCODE_BUTTON_R1 -> Btn.RB
        KeyEvent.KEYCODE_BUTTON_SELECT -> Btn.BACK
        KeyEvent.KEYCODE_BUTTON_START -> Btn.START
        KeyEvent.KEYCODE_BUTTON_MODE -> Btn.GUIDE
        KeyEvent.KEYCODE_BUTTON_THUMBL -> Btn.L3
        KeyEvent.KEYCODE_BUTTON_THUMBR -> Btn.R3
        else -> 0
    }

    private fun dpadBit(code: Int): Int = when (code) {
        KeyEvent.KEYCODE_DPAD_UP -> Btn.D_UP
        KeyEvent.KEYCODE_DPAD_DOWN -> Btn.D_DOWN
        KeyEvent.KEYCODE_DPAD_LEFT -> Btn.D_LEFT
        KeyEvent.KEYCODE_DPAD_RIGHT -> Btn.D_RIGHT
        else -> 0
    }

    private fun setBit(bits: Int, bit: Int, on: Boolean) =
        if (on) bits or bit else bits and bit.inv()

    private fun i16(v: Float) = (v.coerceIn(-1f, 1f) * 32767f).toInt()

    private fun hasAxis(e: MotionEvent, vararg axes: Int) =
        axes.any { e.device?.getMotionRange(it, e.source) != null }

    // The L2/R2 key is only a fallback for pads with no analog axis. Pads with
    // analog (Hall effect) triggers can also send the key at a small pull, which
    // would pin the trigger to full.
    private fun trigger(axis: Float, key: Boolean, hasAxis: Boolean) =
        if (hasAxis) (axis.coerceIn(0f, 1f) * 255f).toInt()
        else if (key) 255 else (axis.coerceIn(0f, 1f) * 255f).toInt()
}

/**
 * Relay mode: every physical pad tracked on its own and reported on
 * "xpadlink/relay/events". Active exactly while Dart listens there. Main thread only.
 */
internal class RelayInput(private val act: MainActivity) {
    private companion object {
        const val TAG = "xpadlink"
        const val RETAG_MS = 1500L
    }

    private class Pad(d: InputDevice) {
        val input = PadInput().apply {
            analogTriggers(
                hasJoyAxis(d, MotionEvent.AXIS_LTRIGGER) || hasJoyAxis(d, MotionEvent.AXIS_BRAKE),
                hasJoyAxis(d, MotionEvent.AXIS_RTRIGGER) || hasJoyAxis(d, MotionEvent.AXIS_GAS),
            )
        }
        var sent = input.state()
        val rightOnRxRy = !hasJoyAxis(d, MotionEvent.AXIS_Z) && !hasJoyAxis(d, MotionEvent.AXIS_RZ) &&
            hasJoyAxis(d, MotionEvent.AXIS_RX) && hasJoyAxis(d, MotionEvent.AXIS_RY)
    }

    private var sink: EventChannel.EventSink? = null
    private var focused = false
    private val pads = LinkedHashMap<Int, Pad>()

    val active get() = sink != null

    fun start(events: EventChannel.EventSink) {
        sink = events
        Log.i(TAG, "relay started, focused=$focused")
        unbuffered(true)
        for (id in InputDevice.getDeviceIds()) refresh(id)
        if (!focused) events.success(mapOf("type" to "pause"))
    }

    fun stop() {
        if (!active) return
        for (id in pads.keys) cancelRumble(id)
        pads.clear()
        sink = null
        unbuffered(false)
        dim(false)
        Log.i(TAG, "relay stopped")
    }

    /** Input arrives only while the window has focus, so a held button would stick without this. */
    fun setFocused(on: Boolean) {
        if (on == focused) return
        focused = on
        val s = sink ?: return
        if (on) {
            unbuffered(true)
            s.success(mapOf("type" to "resume"))
            return
        }
        for ((id, p) in pads) {
            p.input.reset()
            sendState(id, p)
            cancelRumble(id)
        }
        s.success(mapOf("type" to "pause"))
    }

    /** A device was added or changed, or relay mode just started. */
    fun refresh(id: Int) {
        if (!active) return
        val d = InputDevice.getDevice(id) ?: return
        val why = rejectReason(d)
        if (why == null) {
            if (id !in pads) add(d)
            return
        }
        if (id in pads) {
            cancelRumble(id)
            removed(id)
        }
        if (isExternal(d)) {
            // Some pads have a phone game mode that fakes screen taps or typing. Say so on screen.
            val mode = when {
                has(d.sources, InputDevice.SOURCE_TOUCHSCREEN) -> "touchscreen"
                d.keyboardType == InputDevice.KEYBOARD_TYPE_ALPHABETIC -> "keyboard"
                else -> null
            }
            if (mode != null) sink?.success(mapOf("type" to "skipped", "id" to id, "name" to d.name, "mode" to mode))
            val seenAs = when {
                mode == "touchscreen" -> ", Android reports it as a touchscreen"
                has(d.sources, InputDevice.SOURCE_MOUSE) -> ", Android reports it as a mouse"
                d.keyboardType == InputDevice.KEYBOARD_TYPE_ALPHABETIC -> ", Android reports it as a keyboard"
                else -> ""
            }
            Log.w(
                TAG,
                "relay: not a pad: id=$id '${d.name}' vendor=${d.vendorId} product=${d.productId} " +
                    "sources=0x${Integer.toHexString(d.sources)} keyboardType=${d.keyboardType}: $why$seenAs"
            )
        }
    }

    fun removed(id: Int) {
        pads.remove(id)
        sink?.success(mapOf("type" to "remove", "id" to id))
    }

    /** True if consumed. Everything from a pad is, so B, Back or the D-pad never navigate the app. */
    fun key(e: KeyEvent): Boolean {
        val p = padFor(e.deviceId, e.device) ?: return navigates(e.keyCode) && isExternal(e.device)
        if (!focused || e.repeatCount > 0) return true
        if (e.action != KeyEvent.ACTION_DOWN && e.action != KeyEvent.ACTION_UP) return true
        val code = if (e.keyCode == KeyEvent.KEYCODE_BACK) KeyEvent.KEYCODE_BUTTON_SELECT else e.keyCode
        if (p.input.key(code, e.action == KeyEvent.ACTION_DOWN, true)) {
            if (p.input.state() != p.sent) sendState(e.deviceId, p)
        } else {
            act.logLimited(
                "key${e.deviceId}-$code",
                "unmapped pad key ${KeyEvent.keyCodeToString(code)} from '${e.device?.name}'"
            )
        }
        return true
    }

    /** True if consumed. Unhandled joystick motion would turn into D-pad keys, so none gets through. */
    fun motion(e: MotionEvent): Boolean {
        if (!has(e.source, InputDevice.SOURCE_JOYSTICK)) return blocksTouch(e)
        val p = padFor(e.deviceId, e.device) ?: return true
        if (!focused || e.action != MotionEvent.ACTION_MOVE) return true
        p.input.motion(e, p.rightOnRxRy)
        if (p.input.state() != p.sent) sendState(e.deviceId, p)
        return true
    }

    /**
     * The touchpad of a DualShock acts as a mouse, and a pad in a phone game mode as a
     * touchscreen. Neither may click the UI: only the phone's own screen does.
     */
    fun blocksTouch(e: MotionEvent) =
        has(e.source, InputDevice.SOURCE_MOUSE) || has(e.source, InputDevice.SOURCE_TOUCHPAD) || isExternal(e.device)

    private fun isExternal(d: InputDevice?) =
        d != null && !d.isVirtual && Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q && d.isExternal

    /** Keys that move around the UI. Volume and media keys of a headset still work. */
    private fun navigates(code: Int) = KeyEvent.isGamepadButton(code) || when (code) {
        KeyEvent.KEYCODE_BACK, KeyEvent.KEYCODE_ESCAPE, KeyEvent.KEYCODE_TAB, KeyEvent.KEYCODE_SPACE,
        KeyEvent.KEYCODE_ENTER, KeyEvent.KEYCODE_NUMPAD_ENTER, KeyEvent.KEYCODE_DPAD_CENTER,
        KeyEvent.KEYCODE_DPAD_UP, KeyEvent.KEYCODE_DPAD_DOWN,
        KeyEvent.KEYCODE_DPAD_LEFT, KeyEvent.KEYCODE_DPAD_RIGHT -> true
        else -> false
    }

    /** Motors 0..65535, ms 0 means "until stopped". Only ever this pad, never the phone. */
    fun rumble(id: Int, strong: Int, weak: Int, ms: Int): Boolean {
        if (!focused || id !in pads) return false
        val d = InputDevice.getDevice(id) ?: return false
        if (!canRumble(d)) return false
        val s = strong.coerceIn(0, 65535) * 255 / 65535
        val w = weak.coerceIn(0, 65535) * 255 / 65535
        if (s == 0 && w == 0) {
            cancelRumble(id)
            return true
        }
        return act.vibratePad(d, s, w, act.rumbleMs(ms))
    }

    fun dim(on: Boolean) {
        act.window.attributes = act.window.attributes.apply {
            screenBrightness = if (on) 0.01f else WindowManager.LayoutParams.BRIGHTNESS_OVERRIDE_NONE
        }
    }

    private fun padFor(id: Int, d: InputDevice?): Pad? =
        pads[id] ?: if (d != null && rejectReason(d) == null) add(d) else null

    private fun add(d: InputDevice): Pad {
        val p = Pad(d)
        pads[d.id] = p
        val transport = transport(d)
        Log.i(TAG, "relay: pad id=${d.id} '${d.name}' transport=$transport rightOnRxRy=${p.rightOnRxRy}")
        sink?.success(
            mapOf(
                "type" to "add",
                "id" to d.id,
                "key" to d.descriptor,
                "name" to d.name,
                "transport" to transport,
                "rumble" to canRumble(d),
            )
        )
        // The USB list can lag behind the input device, and a new twin changes the answer.
        act.window.decorView.postDelayed({ retag() }, RETAG_MS)
        return p
    }

    private fun retag() {
        for (id in pads.keys) {
            val d = InputDevice.getDevice(id) ?: continue
            sink?.success(mapOf("type" to "transport", "id" to id, "transport" to transport(d)))
        }
    }

    private fun sendState(id: Int, p: Pad) {
        p.sent = p.input.state()
        sink?.success(mapOf("type" to "state", "id" to id) + p.sent)
    }

    /**
     * Null for a real pad. The motion sensor and touchpad of a DualShock can be
     * devices of their own (no buttons or no stick), or be merged into the pad.
     */
    private fun rejectReason(d: InputDevice): String? = when {
        d.isVirtual -> "virtual"
        !isPad(d.sources) -> "no gamepad or joystick source"
        !hasJoyAxis(d, MotionEvent.AXIS_X) || !hasJoyAxis(d, MotionEvent.AXIS_Y) -> "no stick"
        d.hasKeys(KeyEvent.KEYCODE_BUTTON_A, KeyEvent.KEYCODE_BUTTON_1).none { it } -> "no gamepad buttons"
        else -> null
    }

    /**
     * Best effort: Android does not tell which bus an input device is on, so look
     * for its ids among the USB devices. One dongle can carry several pads, and the
     * same model can be on USB and Bluetooth at once: then it is "unknown".
     */
    private fun transport(d: InputDevice): String = try {
        val usb = (act.getSystemService(Context.USB_SERVICE) as UsbManager).deviceList.values
            .count { it.vendorId == d.vendorId && it.productId == d.productId }
        val same = InputDevice.getDeviceIds().toList().mapNotNull { InputDevice.getDevice(it) }
            .count { it.vendorId == d.vendorId && it.productId == d.productId && rejectReason(it) == null }
        when {
            usb == 0 && Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q && !d.isExternal -> "unknown" // built in
            usb == 0 -> "bluetooth"
            usb < same -> "unknown"
            else -> "usb"
        }
    } catch (e: Exception) {
        Log.w(TAG, "relay: cannot list USB devices: $e")
        "unknown"
    }

    // VibrationEffect needs API 26.
    private fun canRumble(d: InputDevice) =
        Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && act.padVibratorCount(d) > 0

    private fun cancelRumble(id: Int) {
        try {
            InputDevice.getDevice(id)?.let { act.cancelPad(it) }
        } catch (e: Exception) {
            Log.w(TAG, "relay: cancel vibration failed: $e")
        }
    }

    /** Deliver joystick samples as they arrive instead of once per frame. */
    private fun unbuffered(on: Boolean) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            act.window.decorView.requestUnbufferedDispatch(
                if (on) InputDevice.SOURCE_CLASS_JOYSTICK else InputDevice.SOURCE_CLASS_NONE
            )
        }
    }
}

private fun has(sources: Int, source: Int) = (sources and source) == source

private fun hasJoyAxis(d: InputDevice, axis: Int) =
    d.getMotionRange(axis, InputDevice.SOURCE_JOYSTICK) != null
