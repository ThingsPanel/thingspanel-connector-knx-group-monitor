#!/usr/bin/env python3
"""Deterministic KNXnet/IP tunneling gateway simulator for the campus case."""

import os
from pathlib import Path
import signal
import select
import socket
import struct
import threading

HOST = "0.0.0.0"
PORT = int(os.environ.get("PORT", "3671"))
READ_COUNT_FILE = os.environ.get("READ_COUNT_FILE")
GROUP_ADDRESS = 0x0801
VALUES = {0x0801:bytes([1]),0x0802:bytes([128]),0x0803:bytes([0x0c,0x1a])}
CHANNEL = 9
stop = threading.Event()


def frame(service, payload):
    size = 6 + len(payload)
    return b"\x06\x10" + struct.pack(">HH", service, size) + payload


def send(sock, peer, service, payload):
    packet=frame(service,payload)
    if os.environ.get("XKNX_VERIFY")=="1":
        from xknx.knxip import KNXIPFrame
        parsed,rest=KNXIPFrame.from_knx(packet)
        assert not rest and parsed.to_knx()==packet
    sock.sendto(packet,peer)


def handle(sock, data, peer):
    if len(data) < 6 or data[:2] != b"\x06\x10":
        return
    if os.environ.get("XKNX_VERIFY")=="1":
        from xknx.knxip import KNXIPFrame
        parsed,rest=KNXIPFrame.from_knx(data)
        assert not rest and parsed.to_knx()==data
        if hasattr(parsed.body,"raw_cemi"):
            from xknx.cemi import CEMIFrame
            CEMIFrame.from_knx(parsed.body.raw_cemi)
    service = struct.unpack(">H", data[2:4])[0]
    body = data[6:]
    if service == 0x0205:  # CONNECT_REQUEST
        # Channel, status, data HPAI, and assigned tunneling individual address.
        response = bytes([CHANNEL,0,8,1,0,0,0,0])+DATA_PORT.to_bytes(2,"big")+bytes([4,4,0x11,1])
        send(sock, peer, 0x0206, response)
    elif service == 0x0420 and len(body) >= 15:  # TUNNELING_REQUEST
        assert body[0]==4
        channel, sequence = body[1], body[2]
        cemi = body[4:]
        if channel != CHANNEL or len(cemi) < 11:
            return
        destination = struct.unpack(">H", cemi[6:8])[0]
        if cemi[10]&0xc0 == 0x80 and destination-0x100 in VALUES:
            VALUES[destination-0x100] = bytes([cemi[10]&1]) if destination==0x0901 else cemi[11:]
            send(sock,peer,0x0421,bytes([4,channel,sequence,0]))
        elif cemi[9:11] == b"\x00\x00" and destination in VALUES:
            send(sock,peer,0x0421,bytes([4,channel,sequence,0]))
            value=VALUES[destination]
            apdu=bytes([0,0x40|value[0]]) if destination==0x0801 else bytes([0,0x40])+value
            response=bytes([0x29,0,0xbc,0xe0,0x11,1,destination>>8,destination&255,len(apdu)-1])+apdu
            send(sock,peer,0x0420,bytes([4,channel,0,0])+response)
    elif service == 0x0209 and len(body) >= 2:  # DISCONNECT_REQUEST
        send(sock, peer, 0x020A, bytes([body[0], 0]))


def main():
    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    sock.bind((HOST, PORT))
    data_sock=socket.socket(socket.AF_INET,socket.SOCK_DGRAM)
    data_sock.bind((HOST,0))
    global DATA_PORT
    DATA_PORT=data_sock.getsockname()[1]
    print(f"KNX simulator listening on {HOST}:{PORT}", flush=True)
    signal.signal(signal.SIGTERM, lambda *_: stop.set())
    signal.signal(signal.SIGINT, lambda *_: stop.set())
    while not stop.is_set():
        try:
            ready,_,_=select.select([sock,data_sock],[],[],.5)
            for active in ready:
                data,peer=active.recvfrom(4096)
                handle(active,data,peer)
        except socket.timeout:
            continue
    sock.close()


if __name__ == "__main__":
    main()
