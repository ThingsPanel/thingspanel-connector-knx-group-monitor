#!/usr/bin/env python3
"""Isolated end-to-end test for KNX SDK discovery, binding, and MQTT telemetry."""

from contextlib import ExitStack
import json
import os
from pathlib import Path
import shutil
import socket
import subprocess
import tempfile
import threading
import time
import urllib.parse
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


ROOT = Path(__file__).resolve().parent.parent
SERVICE_ID = "knx-group-monitor"
RUNTIME_TOKEN = "local-e2e-token"
DPT = os.environ.get("TEST_DPT", "1.001")
INDEX = {"1.001":1,"5.001":2,"9.001":3}[DPT]
METHOD = {"1.001":"set_switch","5.001":"set_brightness","9.001":"set_temperature"}[DPT]
MQTT_USER = "knx-e2e-device"
GA = 0x0801
accesses = []


def free_port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


class Platform(BaseHTTPRequestHandler):
    def log_message(self, *_args):
        pass

    def respond(self, data):
        body = json.dumps({"code": 200, "data": data}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):
        if self.headers.get("Authorization") != "Bearer " + RUNTIME_TOKEN:
            self.send_error(401)
            return
        request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if request.get("service_identifier") != SERVICE_ID:
            self.send_error(403)
            return
        if self.path == "/api/v1/plugin/service/access/list":
            self.respond(accesses)
        elif self.path == "/api/v1/plugin/heartbeat":
            self.respond({})
        else:
            self.send_error(404)


def start(stack, *args, **kwargs):
    proc = subprocess.Popen(args, **kwargs)

    def stop():
        if proc.poll() is not None:
            return
        proc.terminate()
        try:
            proc.wait(timeout=3)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait(timeout=3)

    stack.callback(stop)
    return proc


def wait_health(proc, url):
    for _ in range(80):
        if proc.poll() is not None:
            raise RuntimeError("connector exited during startup")
        try:
            with urllib.request.urlopen(url + "/health", timeout=1) as response:
                body = json.load(response)
            if body.get("serviceIdentifier") == SERVICE_ID:
                return
        except (OSError, ValueError):
            time.sleep(0.1)
    raise TimeoutError("connector health endpoint did not become ready")


def get_json(url):
    with urllib.request.urlopen(url, timeout=5) as response:
        return json.load(response)


def main():
    if not shutil.which("mosquitto") or not shutil.which("mosquitto_sub"):
        raise RuntimeError("mosquitto and mosquitto_sub must be installed")
    global accesses
    with ExitStack() as stack:
        temp = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="knx-e2e-")))
        subprocess.run(["go", "build", "-p", "2", "-o", str(temp / "connector"), "."], cwd=ROOT, check=True)
        gateway_port = free_port()
        count_file = temp / "reads.count"
        simulator_env = {**os.environ, "PORT": str(gateway_port), "READ_COUNT_FILE": str(count_file)}
        simulator = start(stack, os.environ.get("SIM_PYTHON", "python3"), str(ROOT / "protocol-tests" / "sim.py"), env=simulator_env, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, text=True)
        time.sleep(0.15)
        if simulator.poll() is not None:
            raise RuntimeError("KNX simulator failed to start")

        platform = ThreadingHTTPServer(("127.0.0.1", 0), Platform)
        threading.Thread(target=platform.serve_forever, daemon=True).start()
        stack.callback(platform.shutdown)
        stack.callback(platform.server_close)
        platform_url = f"http://127.0.0.1:{platform.server_port}"

        broker_port = free_port()
        broker = start(stack, "mosquitto", "-p", str(broker_port), stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        time.sleep(0.4)
        if broker.poll() is not None:
            raise RuntimeError("isolated Mosquitto failed to start")

        listen_addr = f"127.0.0.1:{free_port()}"
        env = {k: v for k, v in os.environ.items() if not k.startswith(("TP_", "MQTT_", "THINGSPANEL_", "CONNECTOR_"))}
        env.update({
            "CONNECTOR_LISTEN_ADDR": listen_addr,
            "TP_MQTT_BROKER": f"tcp://127.0.0.1:{broker_port}",
            "CONNECTOR_SERVICE_IDENTIFIER": SERVICE_ID,
            "CONNECTOR_INSTANCE_ID": "campus-e2e",
            "SERVICE_SYNC_INTERVAL": "5s",
            "TP_PLUGIN_RUNTIME_TOKEN": RUNTIME_TOKEN,
            "THINGSPANEL_BACKEND_URL": platform_url,
        })
        app = start(stack, str(temp / "connector"), env=env, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, text=True)
        app_url = "http://" + listen_addr
        wait_health(app, app_url)

        voucher_obj = {
            "gateway_host": "127.0.0.1",
            "gateway_port": gateway_port,
            "source_id": "e2e-campus-knx", "enable_control": True,
            "timeout_ms": 800,
            "group_points": [{"address": f"1/0/{INDEX}", "name": "模拟灯反馈", "dpt": DPT, "write_address":f"1/1/{INDEX}"}],
        }
        voucher = json.dumps(voucher_obj, ensure_ascii=False)
        query = urllib.parse.urlencode({"voucher": voucher, "page": 1, "page_size": 10})
        discovered = get_json(app_url + "/api/v1/plugin/device/list?" + query)["data"]
        assert discovered["total"] == 1, discovered
        item = discovered["list"][0]
        device = {
            "id": "e2e-device-1",
            "device_number": item["device_number"],
            "protocol_config": item["protocol_config"],
            "voucher": json.dumps({"username": MQTT_USER}),
        }
        accesses = [{"id": "e2e-access-1", "tenant_id": "e2e-tenant", "voucher": voucher, "devices": [device]}]

        sub = start(stack, "mosquitto_sub", "-h", "127.0.0.1", "-p", str(broker_port), "-u", MQTT_USER,
                    "-t", "devices/telemetry", "-C", "1", "-W", "20", stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True)
        output, _ = sub.communicate(timeout=22)
        readings = [json.loads(line) for line in output.splitlines() if line.strip()]
        assert len(readings)==1 and readings[0]["dpt"]==DPT, readings
        def command(mid, params, success=True):
            acksub=start(stack,"mosquitto_sub","-h","127.0.0.1","-p",str(broker_port),"-t","devices/command/response/"+mid,"-C","1","-W","8",stdout=subprocess.PIPE,text=True)
            telemetry = start(stack,"mosquitto_sub","-h","127.0.0.1","-p",str(broker_port),"-t","devices/telemetry","-C","1","-W","8",stdout=subprocess.PIPE,text=True) if success else None
            time.sleep(.25)
            subprocess.run(["mosquitto_pub","-h","127.0.0.1","-p",str(broker_port),"-t","plugin/knx-group-monitor/devices/command/"+item["device_number"]+"/"+mid,"-m",json.dumps({"method":METHOD,"params":params})],check=True)
            ack=json.loads(acksub.communicate(timeout=10)[0]);assert (ack["result"]==0)==success,ack
            if telemetry:
                feedback=json.loads(telemetry.communicate(timeout=10)[0]); assert abs(float(feedback["value"])-float(params["value"]))<0.21, feedback
        command("off",{"value":False if INDEX==1 else 20})
        command("on",{"value":True if INDEX==1 else 30})
        command("off",{"value":False},False)
        command("address",{"value":False,"address":"1/1/2"},False)
        print(f"PASS: real SDK MQTT DPT {DPT} write and independent feedback ACK; duplicate and arbitrary address rejected")

if __name__ == "__main__":
    main()
