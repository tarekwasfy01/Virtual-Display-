Virtual Display DL-165

Single-file Windows x64 application. It embeds and installs the supplied USB/IP drivers, starts a native USB/IP DL-165 laboratory server, and attaches the exported device through an existing usbip.exe client.

The app searches usbip.exe next to itself and in the installed Virtual Cables Pro / Virtual Surround Cables / USBip locations.

Experimental: Stop / Detach immediately if Windows becomes unstable.


Adaptive Windows DisplayLink handshake
--------------------------------------
The default runtime now tracks the channel selected by request 40/12 instead
of returning fixed four-byte values blindly.

State behavior:
- 40/12 stores the exact 16-byte key sent by the Windows DisplayLink driver.
- C0/05 index 0002 returns 01 00 00 00 once a valid channel has been selected.
- C0/06 returns device-ready 01 00 00 00.
- C0/13 reports the channel/ACK state.
- 40/14 advances the channel ACK state.
- C0/02 continues to expose EDID bytes using the DL-1x5 I2C-sub-I/O convention.
- USB topology remains FF/00/00 with Bulk-OUT endpoint 0x01 only.
- The first Bulk-OUT frame is highlighted in the log.

The manual four-byte fields remain available as a fallback before a valid
40/12 channel has been selected.


Windows-driver-informed protocol update
---------------------------------------
- Exact C0/02 response format from historical Windows DisplayLink USB traces:
  one 00 status byte followed by consecutive EDID bytes.
- Valid DisplayLink 0x5F vendor descriptor with key 0x0200.
- Conservative automatic handshake profile rotation only if Windows restarts
  its 40/12 channel initialization and no Bulk-OUT has appeared.
- No extra endpoints. Interface remains FF/00/00 and endpoint 0x01 Bulk-OUT.
