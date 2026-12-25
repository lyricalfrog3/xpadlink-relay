# Security policy

## Reporting a vulnerability

Please don't open a public issue. Use **Report a vulnerability** on the repository's Security tab. Include the version or commit, what an attacker needs (same network, the token, local access) and steps to reproduce.

Only the latest release gets fixes. If the problem also exists in the original [XPadLink](https://github.com/josuebrunel/xpadlink), please report it there too.

## What to expect from the design

These are known limits, not vulnerabilities:

- Wi-Fi traffic, including the token, is not encrypted. Anyone who can capture traffic on the network can read it.
- The app connects to the last server when it opens, on whatever network the phone is on. On a strange network, a device at the same address would receive the token.
- Anyone with the token can send gamepad input and take over a controller's slot.
- Discovery tells the local network the PC's host name.

Anything else that lets someone without the token create a pad, send input, crash the server, or reach more than gamepad input is a vulnerability.
