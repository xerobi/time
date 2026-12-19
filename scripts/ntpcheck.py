#!/usr/bin/env python3
"""Send one NTPv4 client request and print what came back. Exit 0 on a valid reply.

usage: ntpcheck.py HOST [PORT]
"""
import socket
import struct
import sys
import time

host = sys.argv[1]
port = int(sys.argv[2]) if len(sys.argv) > 2 else 123

pkt = bytearray(48)
pkt[0] = (0 << 6) | (4 << 3) | 3  # LI=0, VN=4, Mode=3 (client)
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
s.settimeout(3)
t0 = time.time()
try:
    s.sendto(bytes(pkt), (host, port))
    data, _ = s.recvfrom(512)
except OSError as e:
    print(f"no reply from {host}:{port}: {e}")
    sys.exit(1)
rtt = time.time() - t0
if len(data) < 48 or (data[0] & 7) != 4:
    print(f"unexpected reply ({len(data)} bytes, mode {data[0] & 7})")
    sys.exit(1)
li, stratum = data[0] >> 6, data[1]
secs = struct.unpack("!I", data[40:44])[0] - 2208988800
print(f"reply from {host}:{port}: stratum={stratum} leap={li} rtt={rtt*1000:.1f}ms server_time={secs}")
