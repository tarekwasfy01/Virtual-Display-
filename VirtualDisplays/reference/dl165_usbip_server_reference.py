#!/usr/bin/env python3
"""Experimental USB/IP virtual display protocol laboratory.

Implements enough USB/IP 1.1 framing for device listing/import and common
control/bulk URBs. It intentionally logs unknown vendor traffic instead of
pretending that the proprietary Windows DisplayLink initialization is known.
"""
from __future__ import annotations
import argparse
import datetime as dt
import logging
import socket
import struct
import threading
import json
import time
from pathlib import Path

USBIP_VERSION = 0x0111
SUPPORTED_VERSIONS = {0x0111, 0x0106, 0x0100}
OP_REQUEST = 0x8000
OP_REPLY = 0x0000
OP_REQ_DEVLIST = 0x8005
OP_REP_DEVLIST = 0x0005
OP_REQ_IMPORT = 0x8003
OP_REP_IMPORT = 0x0003
USBIP_CMD_SUBMIT = 0x00000001
USBIP_CMD_UNLINK = 0x00000002
USBIP_RET_SUBMIT = 0x00000003
USBIP_RET_UNLINK = 0x00000004

VID = 0x17E9
PID = 0x0051  # laboratory profile only
BUSID = b"1-1"
PATH = b"/sys/devices/virtual/usbip/1-1"
WIDTH, HEIGHT, BPP = 1920, 1080, 2
FRAMEBUFFER = bytearray()  # Safe capture mode: no active framebuffer

ROOT = Path(__file__).resolve().parent.parent
LOG_DIR = ROOT / "logs"
LOG_DIR.mkdir(exist_ok=True)
log_name = LOG_DIR / f"usbip-dl165-{dt.datetime.now():%Y%m%d-%H%M%S}.log"
logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s",
                    handlers=[logging.FileHandler(log_name, encoding="utf-8"), logging.StreamHandler()])

# 1080p60 EDID, generated as a generic digital monitor and checksum-corrected.
def make_edid() -> bytes:
    e = bytearray(128)
    e[0:8] = bytes.fromhex("00ffffffffffff00")
    e[8:10] = bytes.fromhex("5a63")
    e[10:12] = bytes.fromhex("3412")
    e[12:16] = struct.pack("<I", 1)
    e[16], e[17] = 1, 36
    e[18], e[19] = 1, 4
    e[20] = 0x80
    e[21], e[22] = 52, 29
    e[23] = 0x78
    e[24] = 0x0A
    e[35] = 0x01
    e[36] = 0x01
    e[38:54] = bytes([0x01] * 16)
    # 1920x1080@60 detailed timing: 148.5 MHz
    e[54:72] = bytes.fromhex("023a801871382d40582c4500132b2100001e")
    def descriptor(tag: int, text: str) -> bytes:
        payload = text.encode("ascii", "replace")[:13].ljust(13, b" ")
        return b"\x00\x00\x00" + bytes([tag]) + b"\x00" + payload
    e[72:90] = descriptor(0xFC, "Virtual 1080p")
    e[90:108] = descriptor(0xFF, "STAGE4-DL165")
    # Range limits: 50-75 Hz V, 30-83 kHz H, 170 MHz max clock.
    e[108:126] = bytes([0,0,0,0xFD,0,50,75,30,83,17,0,10,32,32,32,32,32,32])
    e[126] = 0
    e[127] = (-sum(e[:127])) & 0xFF
    return bytes(e)


EDID = make_edid()

# DisplayLink vendor descriptor (type 0x5F). It advertises a Full-HD-capable
# pixel limit using the key/value format consumed by the open UDL driver.
def make_vendor_descriptor() -> bytes:
    # key 0x0200, length 4, value 2,080,000 pixels (little-endian)
    payload = struct.pack("<HBI", 0x0200, 4, 2_073_600)
    total = 5 + len(payload)
    return bytes([total, 0x5F, 0x01, 0x00, total - 2]) + payload

VENDOR_DESCRIPTOR = make_vendor_descriptor()

# DL-1x5 devices expose one vendor-specific interface with one Bulk-OUT
# endpoint.  The open Linux driver only requires endpoint 0x01 OUT; the
# previous artificial Bulk-IN endpoint changed the topology seen by Windows
# and prevented the DisplayLink miniport from completing its child-monitor
# initialization.
DEVICE_DESC = bytes([
    18, 1, 0x00, 0x02, 0x00, 0x00, 0x00, 64,
    VID & 0xFF, VID >> 8, PID & 0xFF, PID >> 8,
    0x00, 0x01, 1, 2, 3, 1
])
INTERFACE_DESC = bytes([
    9, 4, 0, 0, 1, 0xFF, 0x00, 0x00, 0
])
ENDPOINT_OUT_DESC = bytes([
    7, 5, 0x01, 2, 0x00, 0x02, 0
])
_config_total = 9 + len(INTERFACE_DESC) + len(VENDOR_DESCRIPTOR) + len(ENDPOINT_OUT_DESC)
CONFIG_DESC = bytes([
    9, 2, _config_total & 0xFF, _config_total >> 8, 1, 1, 0, 0x80, 50
]) + INTERFACE_DESC + VENDOR_DESCRIPTOR + ENDPOINT_OUT_DESC
STRINGS = {
    0: bytes([4, 3, 0x09, 0x04]),
    1: None, 2: None, 3: None,
}
def usb_string(text: str) -> bytes:
    raw = text.encode("utf-16le")
    return bytes([len(raw)+2, 3]) + raw
STRINGS[1] = usb_string("DisplayLink")
STRINGS[2] = usb_string("USB VGA Adaptor")
STRINGS[3] = usb_string("STAGE4-DL165-0001")



def recvall(sock: socket.socket, n: int) -> bytes:
    data = bytearray()
    while len(data) < n:
        chunk = sock.recv(n - len(data))
        if not chunk:
            raise ConnectionError("peer disconnected")
        data += chunk
    return bytes(data)


def pad(data: bytes, size: int) -> bytes:
    return data[:size].ljust(size, b"\0")


def device_base_record() -> bytes:
    """USB/IP usb_device structure: exactly 312 bytes."""
    record = b"".join([
        pad(PATH, 256),
        pad(BUSID, 32),
        struct.pack(
            "!IIIHHHBBBBBB",
            1, 1, 3,              # busnum, devnum, USB_SPEED_HIGH
            VID, PID, 0x0100,     # VID, PID, bcdDevice
            0, 0, 0,              # device class/subclass/protocol
            1,                    # active configuration value
            1,                    # number of configurations
            1,                    # number of interfaces
        ),
    ])
    assert len(record) == 312, len(record)
    return record

def devlist_device_record() -> bytes:
    """DEVLIST adds one 4-byte usb_interface record."""
    record = device_base_record() + struct.pack("!BBBB", 0xFF, 0, 0, 0)
    assert len(record) == 316, len(record)
    return record


def handle_control(setup: bytes, out_data: bytes, probe_level: int = 0) -> tuple[int, bytes]:
    """Handle only USB-standard requests plus tightly gated capture probes.

    probe_level 0: standards only; all DisplayLink vendor requests STALL.
    probe_level 1: vendor OUT writes are recorded and ACKed; vendor IN still STALLs.
    probe_level 2: exposes the initial status and EDID probes.
    probe_level 3: functional monitor handshake: connected status, channel/status
                   polling, EDID and vendor OUT channel selection.
    """
    bm, req, value, index, length = struct.unpack("<BBHHH", setup)
    logging.info("CTRL bm=%02x req=%02x value=%04x index=%04x len=%d out=%s",
                 bm, req, value, index, length, out_data.hex())
    request_type = bm & 0x60
    direction_in = bool(bm & 0x80)
    recipient = bm & 0x1F

    if request_type == 0x00:  # USB standard requests
        if direction_in and req == 6:  # GET_DESCRIPTOR
            dtype, dindex = value >> 8, value & 0xFF
            if dtype == 1: data = DEVICE_DESC
            elif dtype == 2: data = CONFIG_DESC
            elif dtype == 3: data = STRINGS.get(dindex, b"") or b""
            elif dtype == 0x5F: data = VENDOR_DESCRIPTOR
            else: data = b""
            return 0, data[:length]
        if direction_in and req == 0:  # GET_STATUS
            return 0, b"\x00\x00"[:length]
        if direction_in and req == 8:  # GET_CONFIGURATION
            return 0, b"\x01"[:length]
        if direction_in and req == 10:  # GET_INTERFACE
            return 0, b"\x00"[:length]
        if not direction_in and req in (1, 3):  # CLEAR_FEATURE / SET_FEATURE
            logging.info("STANDARD FEATURE req=%d recipient=%d value=%04x index=%04x", req, recipient, value, index)
            return 0, b""
        if not direction_in and req in (5, 9, 11):  # SET_ADDRESS/CONFIGURATION/INTERFACE
            return 0, b""
        logging.warning("STALL unsupported standard request bm=%02x req=%02x", bm, req)
        return -32, b""

    if request_type == 0x40:  # vendor
        with open(LOG_DIR / "vendor-control.bin", "ab") as f:
            f.write(struct.pack("<QBBHHHI", time.time_ns(), bm, req, value, index, length, len(out_data)))
            f.write(out_data)

        if probe_level >= 2 and direction_in and req == 0x06 and value == 0 and index == 0 and length == 4:
            # Windows polls this four-byte DL-1x5 controller state before it
            # creates a child monitor. Probe 3 advertises an initialized,
            # connected output; Probe 2 retains the conservative zero state.
            data = (b"\x01\x00\x00\x00" if probe_level >= 3 else b"\x00\x00\x00\x00")
            logging.warning("PROBE%d DL STATUS reply=%s", probe_level, data.hex())
            return 0, data[:length]

        if probe_level >= 3 and direction_in and req == 0x13 and value == 0xFFFF and index == 0xFFFF and length == 4:
            # Periodic firmware/channel poll observed from the Windows driver.
            # A completed zero-status reply means no pending controller error.
            data = b"\x00\x00\x00\x00"
            logging.warning("PROBE3 CHANNEL STATUS reply=%s", data.hex())
            return 0, data[:length]

        if probe_level >= 2 and direction_in and req == 0x02 and index == 0x00A1 and length >= 2:
            # DL-1x5 EDID access: wValue high byte is the byte offset; the
            # second returned byte contains the requested EDID byte.
            offset = (value >> 8) & 0xFF
            edid_byte = EDID[offset] if offset < len(EDID) else 0
            data = bytes((0, edid_byte))
            logging.warning("PROBE2 EDID offset=%d value=%02x", offset, edid_byte)
            return 0, data[:length]

        if probe_level >= 3 and not direction_in and req == 0x12 and value == 0 and index == 0:
            expected = bytes.fromhex("57cddca71c885e1560fec697163d47f2")
            if out_data == expected:
                logging.warning("PROBE3 STANDARD CHANNEL selected (16-byte key accepted)")
            else:
                logging.warning("PROBE3 CHANNEL request accepted, payload=%s", out_data.hex())
            return 0, b""

        if probe_level >= 1 and not direction_in:
            logging.warning("PROBE%d ACK vendor OUT bm=%02x req=%02x value=%04x index=%04x bytes=%d",
                            probe_level, bm, req, value, index, len(out_data))
            return 0, b""
        logging.warning("SAFE STALL vendor %s bm=%02x req=%02x value=%04x index=%04x len=%d",
                        "IN" if direction_in else "OUT", bm, req, value, index, length)
        return -32, b""

    logging.warning("STALL unsupported class/reserved request bm=%02x req=%02x", bm, req)
    return -32, b""


def send_ret_submit(sock, seq, devid, direction, ep, status, actual, data=b""):
    hdr = struct.pack("!IIIII", USBIP_RET_SUBMIT, seq, devid, direction, ep)
    body = struct.pack("!iiiii8s", status, actual, 0, 0, 0, b"\0"*8)
    sock.sendall(hdr + body + data)


def urb_loop(sock: socket.socket, probe_level: int = 0):
    """Process URBs without fabricating DisplayLink device responses.

    In capture mode, bulk-IN reads stay pending. Real USB devices commonly keep
    these reads outstanding until status data exists. Returning STALL here made
    the Windows driver stop immediately after SET_CONFIGURATION and prevented us
    from observing its command channel. Bulk-OUT writes are captured and ACKed,
    but no synthetic response is generated. The launcher detaches after six
    seconds, limiting exposure while preserving the real initialization trace.
    """
    logging.info("URB mode entered")
    pending_in: dict[int, tuple[int, int, int, int]] = {}
    while True:
        base = recvall(sock, 20)
        command, seq, devid, direction, ep = struct.unpack("!IIIII", base)
        if command == USBIP_CMD_SUBMIT:
            body = recvall(sock, 28)
            flags, buflen, start_frame, packets, interval, setup = struct.unpack("!Iiiii8s", body)
            out_data = recvall(sock, buflen) if direction == 0 and buflen > 0 else b""
            logging.info(
                "SUBMIT seq=%d devid=%08x dir=%s ep=%d len=%d flags=%08x",
                seq, devid, "IN" if direction else "OUT", ep, buflen, flags,
            )
            if ep == 0:
                status, data = handle_control(setup, out_data, probe_level)
                send_ret_submit(sock, seq, devid, direction, ep, status, len(data), data)
            elif ep == 1 and direction == 0:
                logging.info("BULK OUT seq=%d %d bytes: %s", seq, len(out_data), out_data[:256].hex())
                with open(LOG_DIR / "bulk-out.bin", "ab") as f:
                    f.write(struct.pack("<II", seq, len(out_data)) + out_data)
                # DL-1x5 has a one-way command/data pipe.  Successful completion
                # is the only response required for register, mode and pixel
                # command streams.
                send_ret_submit(sock, seq, devid, direction, ep, 0, len(out_data))
            else:
                logging.warning("STALL unsupported endpoint seq=%d dir=%d ep=%d", seq, direction, ep)
                send_ret_submit(sock, seq, devid, direction, ep, -32, 0, b"")
        elif command == USBIP_CMD_UNLINK:
            body = recvall(sock, 28)
            unlink_seq = struct.unpack("!I", body[:4])[0]
            was_pending = pending_in.pop(unlink_seq, None) is not None
            hdr = struct.pack("!IIIII", USBIP_RET_UNLINK, seq, devid, direction, ep)
            # 0 means the pending request was found/cancelled; -104 mirrors
            # ECONNRESET when the target had already completed or was unknown.
            unlink_status = 0 if was_pending else -104
            sock.sendall(hdr + struct.pack("!i24s", unlink_status, b"\0"*24))
            logging.info("UNLINK seq=%d target=%d pending_found=%s remaining=%d",
                         seq, unlink_seq, was_pending, len(pending_in))
        else:
            raise RuntimeError(f"unknown USB/IP command 0x{command:08x}")


def client(sock: socket.socket, addr, probe_level: int = 0):
    logging.info("Client %s connected", addr)
    try:
        # Port probes connect and immediately close without sending USB/IP data.
        # Treat those as diagnostics rather than protocol errors.
        sock.settimeout(10.0)
        try:
            common = recvall(sock, 8)
        except ConnectionError:
            logging.debug("Client %s closed before USB/IP handshake (port probe)", addr)
            return
        except socket.timeout:
            logging.info("Client %s timed out before USB/IP handshake", addr)
            return
        version, code, status = struct.unpack("!HHI", common)
        reply_version = version if version in SUPPORTED_VERSIONS else USBIP_VERSION
        if version not in SUPPORTED_VERSIONS:
            logging.warning("Client version %04x is unusual; replying as %04x", version, reply_version)
        else:
            logging.info("USB/IP protocol version %04x accepted", version)
        if code == OP_REQ_DEVLIST:
            logging.info("DEVLIST requested")
            payload = struct.pack("!HHII", reply_version, OP_REP_DEVLIST, 0, 1) + devlist_device_record()
            logging.info("DEVLIST reply bytes=%d config=1 interfaces=1", len(payload))
            sock.sendall(payload)
        elif code == OP_REQ_IMPORT:
            busid = recvall(sock, 32).rstrip(b"\0")
            logging.info("IMPORT busid=%r", busid)
            if busid != BUSID:
                logging.warning("Unknown busid %r; rejecting import", busid)
                sock.sendall(struct.pack("!HHI", reply_version, OP_REP_IMPORT, 1))
                return
            payload = struct.pack("!HHI", reply_version, OP_REP_IMPORT, 0) + device_base_record()
            logging.info("IMPORT accepted, reply bytes=%d", len(payload))
            sock.sendall(payload)
            sock.settimeout(None)
            urb_loop(sock, probe_level)
        else:
            logging.error("Unsupported operation %04x", code)
    except (ConnectionError, ConnectionResetError, BrokenPipeError) as exc:
        logging.info("Client %s disconnected: %s", addr, exc)
    except Exception:
        logging.exception("Client session failed")
    finally:
        sock.close()


def protocol_self_test() -> None:
    assert len(device_base_record()) == 312
    assert len(devlist_device_record()) == 316
    assert len(DEVICE_DESC) == 18
    assert len(CONFIG_DESC) == 37
    assert sum(EDID) & 0xFF == 0
    logging.info("SELFTEST PASS: base=312 devlist=316 config=%d one_bulk_out=1 EDID checksum=0", len(CONFIG_DESC))

def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--host", default="0.0.0.0")
    ap.add_argument("--port", type=int, default=3240)
    ap.add_argument("--self-test", action="store_true")
    ap.add_argument("--probe-level", type=int, choices=(0,1,2,3), default=0, help="0=safe; 1=ACK vendor OUT; 2=status+EDID; 3=functional monitor handshake")
    args = ap.parse_args()
    protocol_self_test()
    if args.self_test:
        return
    probe_level = args.probe_level
    logging.info("DL-165 STRICT OUT-ONLY on %s:%d, probe_level=%d, config_len=%d, log=%s",
                 args.host, args.port, probe_level, len(CONFIG_DESC), log_name)
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as server:
        server.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        server.bind((args.host, args.port))
        server.listen(32)
        while True:
            s, a = server.accept()
            threading.Thread(target=client, args=(s, a, probe_level), daemon=True).start()

if __name__ == "__main__":
    main()
