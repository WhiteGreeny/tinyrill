"""Disposable OpenVPN interoperability server, run only inside the lab container."""
import http.server
import json
import os
import pathlib
import socketserver
import struct
import subprocess
import threading

ROOT = pathlib.Path("/fixtures")
ROOT.mkdir(exist_ok=True)
os.chdir(ROOT)


def run(*args):
    subprocess.run(args, check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


def certificate(name, purpose):
    run("openssl", "req", "-new", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256",
        "-nodes", "-subj", "/CN=" + name, "-keyout", name + ".key", "-out", name + ".csr")
    pathlib.Path(name + ".ext").write_text("basicConstraints=CA:FALSE\nkeyUsage=digitalSignature\nextendedKeyUsage=" + purpose + "\n")
    run("openssl", "x509", "-req", "-in", name + ".csr", "-CA", "ca.pem", "-CAkey", "ca.key",
        "-CAcreateserial", "-days", "1", "-extfile", name + ".ext", "-out", name + ".pem")


run("openssl", "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256", "-nodes",
    "-subj", "/CN=tinyrill disposable test CA", "-days", "1", "-keyout", "ca.key", "-out", "ca.pem")
certificate("server", "serverAuth")
certificate("client", "clientAuth")
# Separate short-lived RSA/SHA1 material for the legacy TLS case. This is
# generated only inside the disposable lab container, never from customer keys.
run("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-sha256",
    "-subj", "/CN=tinyrill legacy test CA", "-days", "1", "-keyout", "legacy-ca.key", "-out", "legacy-ca.pem")
for name, purpose in (("legacy-server", "serverAuth"), ("legacy-client", "clientAuth")):
    run("openssl", "req", "-new", "-newkey", "rsa:2048", "-nodes", "-subj", "/CN=" + name,
        "-keyout", name + ".key", "-out", name + ".csr")
    pathlib.Path(name + ".ext").write_text("basicConstraints=CA:FALSE\nkeyUsage=digitalSignature,keyEncipherment\nextendedKeyUsage=" + purpose + "\n")
    run("openssl", "x509", "-req", "-sha1", "-in", name + ".csr", "-CA", "legacy-ca.pem", "-CAkey", "legacy-ca.key",
        "-CAcreateserial", "-days", "1", "-extfile", name + ".ext", "-out", name + ".pem")
run("openssl", "genpkey", "-genparam", "-algorithm", "DH", "-pkeyopt", "group:ffdhe2048", "-out", "legacy-dh.pem")
run("openvpn", "--genkey", "secret", "static.key")
run("openvpn", "--genkey", "tls-crypt-v2-server", "v2-server.key")
run("openvpn", "--tls-crypt-v2", "v2-server.key", "--genkey", "tls-crypt-v2-client", "v2-client.key")
ROOT.joinpath("auth.sh").write_text('#!/bin/sh\n[ "$username" = "labuser" ] && [ "$password" = "lab-password" ]\n')
ROOT.joinpath("auth.sh").chmod(0o700)
ROOT.joinpath("login.txt").write_text("labuser\nlab-password\n")

# Each daemon has its own TUN and subnet INSIDE the container network namespace.
VARIANTS = {
    "udp": (1194, "udp", "10.77.0", "tls-crypt static.key", False, "AES-256-GCM"),
    "tcp": (1195, "tcp-server", "10.78.0", "tls-auth static.key 0", True, "AES-128-GCM"),
    "v2": (1196, "udp", "10.79.0", "tls-crypt-v2 v2-server.key", True, "CHACHA20-POLY1305"),
    "cbc": (1197, "udp", "10.80.0", "", False, "AES-256-CBC"),
    "lzoudp": (1198, "udp", "10.81.0", "", False, "AES-256-GCM"),
    "lzotcp": (1199, "tcp-server", "10.82.0", "", True, "AES-128-GCM"),
    "lzopush": (1200, "udp", "10.83.0", "", False, "AES-256-CBC"),
    "legacy": (1201, "udp", "10.84.0", "tls-auth static.key 0", True, "AES-256-CBC"),
    "legacytls": (1202, "tcp-server", "10.85.0", "tls-auth static.key 0", True, "AES-256-CBC"),
}
processes = {}
logs = {}
lock = threading.Lock()


def start(name):
    log = open(name + ".log", "ab", buffering=0)
    logs.setdefault(name, []).append(log)
    process = subprocess.Popen(["openvpn", "--config", name + ".server.conf"],
                               stdout=subprocess.PIPE if name in ("legacy", "legacytls") else log, stderr=subprocess.STDOUT)
    processes[name] = process
    if name in ("legacy", "legacytls"):
        # Level 9 is required for LZO byte counts. Retain the evidence and
        # diagnostics, without keeping verbose packet dumps or test keys.
        def capture():
            markers = (b"LZO", b"PING", b"TLS: soft reset", b"Initialization Sequence Completed",
                       b"Data Channel:", b"Control Channel:", b"PUSH_REPLY", b"WARNING", b"ERROR", b"Error", b"Exiting")
            for line in process.stdout:
                if any(marker in line for marker in markers):
                    log.write(line)
            process.stdout.close()
        threading.Thread(target=capture, daemon=True).start()


for index, (name, (port, proto, subnet, protection, password, cipher)) in enumerate(VARIANTS.items()):
    config = f"""port {port}
proto {proto}
dev tun{index}
topology subnet
server {subnet}.0 255.255.255.0
ca ca.pem
cert server.pem
key server.key
dh none
data-ciphers {cipher}
data-ciphers-fallback {cipher}
auth SHA256
keepalive 1 5
reneg-sec 8
reneg-bytes 0
reneg-pkts 0
persist-key
persist-tun
push "dhcp-option DNS {subnet}.1"
push "redirect-gateway def1"
push "route 203.0.113.0 255.255.255.0"
verb 3
{protection}
"""
    if password:
        config += "script-security 3\nauth-user-pass-verify /fixtures/auth.sh via-env\n"
    if name == "v2":
        config += "verify-client-cert none\nusername-as-common-name\n"
    if name.startswith("lzo"):
        config += "disable-dco\nallow-compression no\ncomp-lzo no\n"
        if name != "lzoudp":
            config += 'push "comp-lzo no"\n'
    if name in ("legacy", "legacytls"):
        # Match the legacy export's default SHA1, CBC, tls-auth and password.
        # Force real compression in both directions and log its byte counts.
        config = config.replace("auth SHA256\n", "auth SHA1\n").replace("verb 3\n", "verb 9\n")
        config += 'disable-dco\nallow-compression yes\ncomp-lzo yes\npush "comp-lzo"\n'
    if name == "legacytls":
        config = config.replace("ca ca.pem\ncert server.pem\nkey server.key\ndh none\n",
                                "ca legacy-ca.pem\ncert legacy-server.pem\nkey legacy-server.key\ndh legacy-dh.pem\n")
        config += "tls-cert-profile insecure\ntls-version-min 1.2\ntls-version-max 1.2\ntls-cipher DHE-RSA-AES256-GCM-SHA384\n"
    ROOT.joinpath(name + ".server.conf").write_text(config)
    # Export only client material; host ports are supplied by test-openvpn.sh.
    client = f"client\ndev tun\nproto {'tcp-client' if proto == 'tcp-server' else 'udp'}\nremote 127.0.0.1 {os.environ['LAB_' + name.upper() + '_PORT']}\nca ca.pem\nremote-cert-tls server\nauth SHA256\ndata-ciphers {cipher}\ncipher {cipher}\ntun-mtu 1400\n"
    if name != "v2":
        client += "cert client.pem\nkey client.key\n"
    if password:
        client += "auth-user-pass login.txt\n"
    if name == "tcp":
        client += "tls-auth static.key 1\n"
    elif name == "udp":
        client += "tls-crypt static.key\n"
    elif name == "v2":
        client += "tls-crypt-v2 v2-client.key\n"
    if name.startswith("lzo"):
        client += "allow-compression no\n"
        if name != "lzopush":
            client += "comp-lzo no\n"
    if name in ("legacy", "legacytls"):
        client = f"""# openvpn client windows configuration sample
client
dev tun
proto {'tcp-client' if name == 'legacytls' else 'udp'}
remote 127.0.0.1 {os.environ['LAB_' + name.upper() + '_PORT']}
resolv-retry infinite
nobind
persist-key
persist-tun
ca ca.pem
cert client.pem
key client.key
tls-auth static.key 1
auth-user-pass
cipher AES-256-CBC
comp-lzo
mssfix 1400
"""
        if name == "legacytls":
            client = client.replace("ca ca.pem\ncert client.pem\nkey client.key\n",
                                    "ca legacy-ca.pem\ncert legacy-client.pem\nkey legacy-client.key\n")
            client += "tls-cert-profile insecure\n"
    client += "redirect-gateway def1\nblock-outside-dns\n"
    ROOT.joinpath(name + ".ovpn").write_text(client)
    start(name)


class Web(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        payload = b"tinyrill-openvpn-lab\n" * 8192
        self.send_response(200)
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)

    def do_POST(self):
        data = self.rfile.read(int(self.headers.get("Content-Length", "0")))
        self.send_response(200)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def log_message(self, *_):
        pass


class DNS(socketserver.BaseRequestHandler):
    def handle(self):
        data, connection = self.request
        if len(data) < 17:
            return
        i = 12
        while i < len(data) and data[i]:
            i += data[i] + 1
        end = i + 5
        if end > len(data):
            return
        # A-only test zone. Answers point to the first tunnel's web listener.
        address = bytes([10, 77, 0, 1])
        answer = b"\xc0\x0c\x00\x01\x00\x01" + struct.pack("!IH", 1, 4) + address
        connection.sendto(data[:2] + b"\x81\x80\x00\x01\x00\x01\x00\x00\x00\x00" + data[12:end] + answer, self.client_address)


class Control(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        ready = all(p.poll() is None and b"Initialization Sequence Completed" in ROOT.joinpath(n + ".log").read_bytes() for n, p in processes.items())
        self.send_response(200 if ready else 503)
        self.end_headers()
        self.wfile.write(json.dumps({"ready": ready}).encode())

    def do_POST(self):
        name = self.path.removeprefix("/restart/")
        if name not in processes:
            self.send_error(404)
            return
        with lock:
            processes[name].terminate()
            processes[name].wait(timeout=10)
            start(name)
        self.send_response(200)
        self.end_headers()

    def log_message(self, *_):
        pass


for server in [http.server.ThreadingHTTPServer(("0.0.0.0", 18080), Web), socketserver.ThreadingUDPServer(("0.0.0.0", 53), DNS)]:
    threading.Thread(target=server.serve_forever, daemon=True).start()
http.server.ThreadingHTTPServer(("0.0.0.0", 8080), Control).serve_forever()
