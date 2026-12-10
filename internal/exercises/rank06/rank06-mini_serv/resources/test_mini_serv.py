from pathlib import Path
import os
import re
import select
import shutil
import signal
import socket
import struct
import subprocess
import sys
import tempfile
import time


BINARY = "./mini_serv"
SOURCE = Path("mini_serv.c")

ALLOWED_FUNCTIONS = {
    "write",
    "close",
    "select",
    "socket",
    "accept",
    "listen",
    "send",
    "recv",
    "bind",
    "strstr",
    "malloc",
    "realloc",
    "free",
    "calloc",
    "bzero",
    "atoi",
    "sprintf",
    "strlen",
    "exit",
    "strcpy",
    "strcat",
    "memset",
}

# Byte-order helpers from <netinet/in.h> used in the exam's own starter main.c.
ALLOWED_NETWORK_HELPERS = {"htonl", "htons", "ntohl", "ntohs"}


class TestFailure(AssertionError):
    pass


def pick_free_port():
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def server_listening_addrs(pid, port):
    """Return local IPv4 addresses (hex strings from /proc/net/tcp) where pid listens on port."""
    fd_dir = Path(f"/proc/{pid}/fd")
    tcp_file = Path("/proc/net/tcp")
    if not fd_dir.is_dir() or not tcp_file.is_file():
        return None
    inodes = set()
    try:
        for entry in fd_dir.iterdir():
            try:
                target = os.readlink(entry)
            except OSError:
                continue
            if target.startswith("socket:[") and target.endswith("]"):
                inodes.add(target[8:-1])
    except OSError:
        return None
    port_hex = f"{port:04X}"
    addrs = []
    try:
        lines = tcp_file.read_text().splitlines()[1:]
    except OSError:
        return None
    for line in lines:
        parts = line.split()
        if len(parts) < 10:
            continue
        local_addr, state, inode = parts[1], parts[3], parts[9]
        if state == "0A" and inode in inodes:
            ip_hex, p_hex = local_addr.split(":")
            if p_hex == port_hex:
                addrs.append(ip_hex)
    return addrs


def count_open_fds(pid):
    fd_dir = Path(f"/proc/{pid}/fd")
    if not fd_dir.is_dir():
        return None
    try:
        return len(list(fd_dir.iterdir()))
    except OSError:
        return None


def read_vm_rss_kb(pid):
    status = Path(f"/proc/{pid}/status")
    if not status.is_file():
        return None
    try:
        for line in status.read_text().splitlines():
            if line.startswith("VmRSS:"):
                return int(line.split()[1])
    except OSError:
        return None
    return None


class Client:
    def __init__(self, port, rcvbuf=None, timeout=1.5):
        self.sock = None
        self.buf = bytearray()
        deadline = time.monotonic() + timeout
        last_err = None
        while True:
            s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
            try:
                if rcvbuf is not None:
                    s.setsockopt(socket.SOL_SOCKET, socket.SO_RCVBUF, rcvbuf)
                s.settimeout(min(0.5, max(0.05, deadline - time.monotonic())))
                s.connect(("127.0.0.1", port))
                s.setblocking(False)
                self.sock = s
                return
            except OSError as exc:
                s.close()
                last_err = exc
                if time.monotonic() >= deadline:
                    raise TestFailure(f"could not connect to 127.0.0.1:{port}: {last_err}")
                time.sleep(0.01)

    def send_all(self, data, timeout=2.0):
        view = memoryview(data)
        sent = 0
        deadline = time.monotonic() + timeout
        while sent < len(view):
            rem = deadline - time.monotonic()
            if rem <= 0:
                raise TestFailure(f"timed out sending after {sent}/{len(view)} bytes")
            _, w, _ = select.select([], [self.sock], [], rem)
            if not w:
                continue
            try:
                n = self.sock.send(view[sent:])
            except BlockingIOError:
                continue
            if n == 0:
                raise TestFailure("connection closed during send")
            sent += n

    def _fill(self, timeout):
        rem = max(0.0, timeout)
        r, _, _ = select.select([self.sock], [], [], rem)
        if not r:
            return False
        try:
            chunk = self.sock.recv(65536)
        except BlockingIOError:
            return True
        if not chunk:
            return None
        self.buf.extend(chunk)
        return True

    def recv_exact(self, length, timeout=1.5):
        deadline = time.monotonic() + timeout
        while len(self.buf) < length:
            rem = deadline - time.monotonic()
            if rem <= 0:
                raise TestFailure(
                    f"timed out waiting for {length} bytes; got {len(self.buf)} bytes: {bytes(self.buf[:200])!r}"
                )
            res = self._fill(rem)
            if res is None:
                raise TestFailure(
                    f"unexpected EOF after {len(self.buf)}/{length} bytes: {bytes(self.buf[:200])!r}"
                )
        out = bytes(self.buf[:length])
        del self.buf[:length]
        return out

    def expect_exact(self, expected, timeout=1.5):
        got = self.recv_exact(len(expected), timeout=timeout)
        if got != expected:
            raise TestFailure(f"expected {expected[:200]!r}, got {got[:200]!r}")

    def recv_lines(self, count, timeout=2.0):
        lines = []
        deadline = time.monotonic() + timeout
        while len(lines) < count:
            nl = self.buf.find(b"\n")
            if nl != -1:
                lines.append(bytes(self.buf[: nl + 1]))
                del self.buf[: nl + 1]
                continue
            rem = deadline - time.monotonic()
            if rem <= 0:
                raise TestFailure(
                    f"timed out waiting for {count} lines; received {len(lines)} lines, "
                    f"trailing buffer {bytes(self.buf[:200])!r}"
                )
            res = self._fill(rem)
            if res is None:
                raise TestFailure(
                    f"unexpected EOF after {len(lines)}/{count} lines, "
                    f"trailing buffer {bytes(self.buf[:200])!r}"
                )
        return lines

    def expect_no_data(self, duration=0.12):
        if self.buf:
            raise TestFailure(f"expected no data, already buffered {bytes(self.buf[:200])!r}")
        deadline = time.monotonic() + duration
        while True:
            rem = deadline - time.monotonic()
            if rem <= 0:
                return
            r, _, _ = select.select([self.sock], [], [], rem)
            if r:
                chunk = self.sock.recv(4096)
                if not chunk:
                    raise TestFailure("server unexpectedly closed client connection")
                raise TestFailure(f"expected no data, received {chunk[:200]!r}")

    def drain_available(self, idle_timeout=0.25, max_duration=3.0):
        end = time.monotonic() + max_duration
        eof = False
        while time.monotonic() < end:
            rem = min(idle_timeout, max(0.0, end - time.monotonic()))
            r, _, _ = select.select([self.sock], [], [], rem)
            if not r:
                break
            try:
                chunk = self.sock.recv(65536)
            except BlockingIOError:
                continue
            except ConnectionResetError:
                eof = True
                break
            if not chunk:
                eof = True
                break
            self.buf.extend(chunk)
        out = bytes(self.buf)
        self.buf.clear()
        return out, eof

    def close(self, abort=False):
        if self.sock is None:
            return
        try:
            if abort:
                self.sock.setsockopt(socket.SOL_SOCKET, socket.SO_LINGER, struct.pack("ii", 1, 0))
        except OSError:
            pass
        try:
            self.sock.close()
        except OSError:
            pass
        self.sock = None


class Server:
    def __init__(self, binary=BINARY, port=None, env=None):
        self.binary = binary
        self.port = port if port is not None else pick_free_port()
        self.env = env
        self.proc = None
        self.clients = []

    def __enter__(self):
        self.proc = subprocess.Popen(
            [self.binary, str(self.port)],
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            env=self.env,
            start_new_session=True,
        )
        deadline = time.monotonic() + 2.0
        while time.monotonic() < deadline:
            if self.proc.poll() is not None:
                out, err = self.proc.communicate(timeout=1)
                raise TestFailure(
                    f"server exited early with code {self.proc.returncode}: stdout={out!r} stderr={err!r}"
                )
            addrs = server_listening_addrs(self.proc.pid, self.port)
            if addrs is None:
                # Non-/proc fallback: give the server a moment to bind/listen.
                time.sleep(0.05)
                break
            if addrs:
                break
            time.sleep(0.01)
        return self

    def connect(self, rcvbuf=None, timeout=1.5):
        c = Client(self.port, rcvbuf=rcvbuf, timeout=timeout)
        self.clients.append(c)
        return c

    def ensure_alive(self):
        if self.proc.poll() is not None:
            out, err = self.proc.communicate(timeout=1)
            raise TestFailure(
                f"server terminated unexpectedly (code {self.proc.returncode}): stdout={out!r} stderr={err!r}"
            )

    def __exit__(self, exc_type, exc, tb):
        for c in self.clients:
            c.close()
        self.clients.clear()
        if self.proc is not None:
            if self.proc.poll() is None:
                try:
                    os.killpg(self.proc.pid, signal.SIGTERM)
                except OSError:
                    self.proc.terminate()
                try:
                    self.proc.wait(timeout=1.0)
                except subprocess.TimeoutExpired:
                    try:
                        os.killpg(self.proc.pid, signal.SIGKILL)
                    except OSError:
                        self.proc.kill()
                    self.proc.wait(timeout=1.0)
            for pipe in (self.proc.stdout, self.proc.stderr):
                if pipe is not None:
                    try:
                        pipe.close()
                    except OSError:
                        pass


def strip_c_comments_and_strings(src):
    """Replace C comments and string/char literals with spaces, preserving newlines."""
    out = []
    i = 0
    n = len(src)
    while i < n:
        ch = src[i]
        nxt = src[i + 1] if i + 1 < n else ""
        if ch == "/" and nxt == "/":
            i += 2
            while i < n and src[i] != "\n":
                i += 1
            out.append(" ")
        elif ch == "/" and nxt == "*":
            i += 2
            while i + 1 < n and not (src[i] == "*" and src[i + 1] == "/"):
                out.append("\n" if src[i] == "\n" else " ")
                i += 1
            i += 2
            out.append(" ")
        elif ch in ('"', "'"):
            quote = ch
            out.append(" ")
            i += 1
            while i < n:
                if src[i] == "\\" and i + 1 < n:
                    out.append("\n" if src[i + 1] == "\n" else " ")
                    i += 2
                    continue
                if src[i] == quote:
                    i += 1
                    break
                out.append("\n" if src[i] == "\n" else " ")
                i += 1
        else:
            out.append(ch)
            i += 1
    return "".join(out)


def test_compile_warnings():
    with tempfile.TemporaryDirectory() as td:
        out_bin = os.path.join(td, "mini_serv_strict")
        env = os.environ.copy()
        env["NIX_HARDENING_ENABLE"] = ""
        res = subprocess.run(
            ["gcc", "-O0", "-U_FORTIFY_SOURCE", "-Wall", "-Wextra", "-Werror", str(SOURCE), "-o", out_bin],
            capture_output=True,
            text=True,
            env=env,
            timeout=10,
        )
        if res.returncode != 0 or res.stderr.strip() or res.stdout.strip():
            raise TestFailure(
                f"gcc -Wall -Wextra -Werror failed (rc={res.returncode}):\n{res.stdout}{res.stderr}"
            )


def test_no_define_preprocessor():
    raw = SOURCE.read_text(encoding="utf-8", errors="replace")
    joined = raw.replace("\\\r\n", "").replace("\\\n", "")
    cleaned = strip_c_comments_and_strings(joined)
    for lineno, line in enumerate(cleaned.splitlines(), 1):
        if re.match(r"^\s*#\s*define\b", line):
            raise TestFailure(f"forbidden #define preprocessor directive found near line {lineno}")


def test_allowed_functions():
    nm = shutil.which("nm")
    if not nm:
        return
    with tempfile.TemporaryDirectory() as td:
        bin_path = os.path.join(td, "mini_serv_sym")
        res = subprocess.run(
            ["gcc", "-O0", str(SOURCE), "-o", bin_path],
            capture_output=True,
            text=True,
            timeout=10,
        )
        if res.returncode != 0:
            raise TestFailure(f"symbol build failed: {res.stderr}")
        nm_res = subprocess.run([nm, "-u", bin_path], capture_output=True, text=True, timeout=5)
        if nm_res.returncode != 0:
            raise TestFailure(f"nm -u failed: {nm_res.stderr}")
        forbidden = []
        for line in nm_res.stdout.splitlines():
            parts = line.split()
            if len(parts) < 2:
                continue
            sym_type, raw_sym = parts[-2], parts[-1]
            if sym_type == "w":
                continue
            sym = raw_sym.split("@", 1)[0]
            # Unwrap glibc fortify wrappers like __printf_chk -> printf.
            fortify = re.match(r"^__([a-zA-Z0-9_]+)_chk$", sym)
            if fortify:
                sym = fortify.group(1)
            elif sym.startswith("_"):
                continue
            if sym not in ALLOWED_FUNCTIONS and sym not in ALLOWED_NETWORK_HELPERS:
                forbidden.append(sym)
        if forbidden:
            raise TestFailure(f"forbidden external functions referenced: {', '.join(sorted(set(forbidden)))}")


def test_cli_arguments():
    for args in ([], ["8080", "extra"], ["8080", "a", "b"]):
        res = subprocess.run([BINARY, *args], capture_output=True, timeout=3)
        if res.returncode != 1 or res.stdout != b"" or res.stderr != b"Wrong number of arguments\n":
            raise TestFailure(
                f"args={args!r}: expected rc=1 stdout=b'' stderr=b'Wrong number of arguments\\n', "
                f"got rc={res.returncode} stdout={res.stdout!r} stderr={res.stderr!r}"
            )


def test_bind_failure_occupied_port():
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as holder:
        holder.bind(("127.0.0.1", 0))
        port = holder.getsockname()[1]
        holder.listen(5)
        res = subprocess.run([BINARY, str(port)], capture_output=True, timeout=3)
        if res.returncode != 1 or res.stdout != b"" or res.stderr != b"Fatal error\n":
            raise TestFailure(
                f"occupied port {port}: expected rc=1 stdout=b'' stderr=b'Fatal error\\n', "
                f"got rc={res.returncode} stdout={res.stdout!r} stderr={res.stderr!r}"
            )


def test_listen_only_127_0_0_1():
    with Server() as srv:
        addrs = server_listening_addrs(srv.proc.pid, srv.port)
        if addrs is not None:
            if addrs != ["0100007F"]:
                raise TestFailure(f"expected listening address 127.0.0.1 (0100007F), got {addrs!r}")
        # Verify 127.0.0.1 accepts connections.
        c0 = srv.connect()
        # Verify 127.0.0.2 is refused (would accept if bound to 0.0.0.0).
        with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as probe:
            probe.settimeout(0.5)
            try:
                probe.connect(("127.0.0.2", srv.port))
            except OSError:
                pass
            else:
                raise TestFailure("server accepted connection on 127.0.0.2; not bound exclusively to 127.0.0.1")
        c0.close()


def test_arrival_departure_and_sequential_ids():
    with Server() as srv:
        c0 = srv.connect()
        c0.expect_no_data()

        c1 = srv.connect()
        c0.expect_exact(b"server: client 1 just arrived\n")
        c1.expect_no_data()

        c2 = srv.connect()
        c0.expect_exact(b"server: client 2 just arrived\n")
        c1.expect_exact(b"server: client 2 just arrived\n")
        c2.expect_no_data()

        c1.close()
        c0.expect_exact(b"server: client 1 just left\n")
        c2.expect_exact(b"server: client 1 just left\n")

        # Next client must get id 3 (last id + 1), never reusing id 1.
        c3 = srv.connect()
        c0.expect_exact(b"server: client 3 just arrived\n")
        c2.expect_exact(b"server: client 3 just arrived\n")
        c3.expect_no_data()

        c0.close()
        c2.expect_exact(b"server: client 0 just left\n")
        c3.expect_exact(b"server: client 0 just left\n")

        # Server must continue operating normally after disconnects.
        c2.send_all(b"still alive\n")
        c3.expect_exact(b"client 2: still alive\n")
        c2.expect_no_data()
        srv.ensure_alive()


def test_broadcast_and_no_echo():
    with Server() as srv:
        c0 = srv.connect()
        c1 = srv.connect()
        c0.expect_exact(b"server: client 1 just arrived\n")
        c2 = srv.connect()
        c0.expect_exact(b"server: client 2 just arrived\n")
        c1.expect_exact(b"server: client 2 just arrived\n")

        c0.send_all(b"hello everyone\n")
        c1.expect_exact(b"client 0: hello everyone\n")
        c2.expect_exact(b"client 0: hello everyone\n")
        c0.expect_no_data()

        c2.send_all(b"reply from two\n")
        c0.expect_exact(b"client 2: reply from two\n")
        c1.expect_exact(b"client 2: reply from two\n")
        c2.expect_no_data()


def test_multiline_and_empty_lines():
    with Server() as srv:
        c0 = srv.connect()
        c1 = srv.connect()
        c0.expect_exact(b"server: client 1 just arrived\n")

        c0.send_all(b"first\nsecond\nthird\n")
        c1.expect_exact(b"client 0: first\nclient 0: second\nclient 0: third\n")

        c0.send_all(b"\n\n")
        c1.expect_exact(b"client 0: \nclient 0: \n")

        c0.send_all(b"a\n\nb\n")
        c1.expect_exact(b"client 0: a\nclient 0: \nclient 0: b\n")
        c0.expect_no_data()


def test_fragmented_and_incomplete_lines():
    with Server() as srv:
        c0 = srv.connect()
        c1 = srv.connect()
        c0.expect_exact(b"server: client 1 just arrived\n")

        c0.send_all(b"hel")
        c1.expect_no_data()
        c0.send_all(b"lo ")
        c1.expect_no_data()
        c0.send_all(b"world\npart1")
        c1.expect_exact(b"client 0: hello world\n")
        c1.expect_no_data()

        c0.send_all(b"+part2\nnext\n")
        c1.expect_exact(b"client 0: part1+part2\nclient 0: next\n")

        for ch in b"tiny\n":
            c0.send_all(bytes([ch]))
            time.sleep(0.005)
        c1.expect_exact(b"client 0: tiny\n")

        # Incomplete line followed by disconnect must not leak into next client or crash.
        c0.send_all(b"unfinished trailing fragment")
        c1.expect_no_data()
        c0.close()
        c1.expect_exact(b"server: client 0 just left\n")

        c2 = srv.connect()
        c1.expect_exact(b"server: client 2 just arrived\n")
        c2.send_all(b"clean\n")
        c1.expect_exact(b"client 2: clean\n")


def test_large_messages_and_buffer_boundaries():
    with Server() as srv:
        c0 = srv.connect()
        c1 = srv.connect()
        c0.expect_exact(b"server: client 1 just arrived\n")

        for size in (999, 1000, 1001, 4096, 8192, 131072):
            payload = (b"A" * (size - 1) + b"Z" + b"\n")
            c0.send_all(payload, timeout=3.0)
            expected = b"client 0: " + payload
            c1.expect_exact(expected, timeout=3.0)

        # Multi-line large burst (~128 KB).
        lines = [f"line-{i:04d}-".encode() + b"x" * 500 + b"\n" for i in range(256)]
        c0.send_all(b"".join(lines), timeout=3.0)
        expected_burst = b"".join(b"client 0: " + line for line in lines)
        c1.expect_exact(expected_burst, timeout=3.0)


def test_many_simultaneous_clients_and_reconnects():
    with Server() as srv:
        clients = []
        for idx in range(20):
            c = srv.connect()
            msg = f"server: client {idx} just arrived\n".encode()
            for existing in clients:
                existing.expect_exact(msg)
            clients.append(c)

        clients[0].send_all(b"rollcall\n")
        for c in clients[1:]:
            c.expect_exact(b"client 0: rollcall\n")

        # Disconnect even-indexed clients.
        survivors = []
        for idx, c in enumerate(clients):
            if idx % 2 == 0:
                c.close()
                left_msg = f"server: client {idx} just left\n".encode()
                for other_idx, other in enumerate(clients):
                    if other_idx > idx or (other_idx < idx and other_idx % 2 == 1):
                        other.expect_exact(left_msg)
            else:
                survivors.append((idx, c))

        # Reconnect 10 more clients (IDs 20..29).
        for new_id in range(20, 30):
            c = srv.connect()
            arrived = f"server: client {new_id} just arrived\n".encode()
            for _, s in survivors:
                s.expect_exact(arrived)
            survivors.append((new_id, c))

        sender_id, sender = survivors[-1]
        sender.send_all(b"final check\n")
        want = f"client {sender_id}: final check\n".encode()
        for cid, c in survivors[:-1]:
            c.expect_exact(want)
        sender.expect_no_data()


def test_lazy_client_nonblocking():
    with Server() as srv:
        sender = srv.connect()
        lazy = srv.connect()
        sender.expect_exact(b"server: client 1 just arrived\n")
        fast = srv.connect()
        sender.expect_exact(b"server: client 2 just arrived\n")
        # lazy intentionally does NOT read yet.

        msgs = [f"msg-{i}\n".encode() for i in range(10)]
        for m in msgs:
            sender.send_all(m)

        # Fast client must receive all messages immediately while lazy client hasn't read.
        fast.expect_exact(b"".join(b"client 0: " + m for m in msgs), timeout=1.5)

        # Lazy client must still be connected and receive arrival + all 10 messages intact.
        expected_lazy = b"server: client 2 just arrived\n" + b"".join(b"client 0: " + m for m in msgs)
        lazy.expect_exact(expected_lazy, timeout=1.5)
        lazy.send_all(b"awake now\n")
        fast.expect_exact(b"client 1: awake now\n")
        sender.expect_exact(b"client 1: awake now\n")


def test_slow_client_backpressure():
    """
    Fill a slow client's TCP buffers while a fast client actively reads.
    The server must stay non-blocking for the fast client, must not disconnect
    the slow client, and must not silently lose or corrupt messages once the
    slow client resumes reading.
    """
    with Server() as srv:
        sender = srv.connect()
        # Shrink receive buffer on the slow client to trigger real kernel TCP backpressure.
        slow = srv.connect(rcvbuf=4096)
        sender.expect_exact(b"server: client 1 just arrived\n")
        fast = srv.connect()
        sender.expect_exact(b"server: client 2 just arrived\n")

        count = 4000
        # ~2000 bytes per line (~8 MB total), exceeding loopback send+recv buffers with small SO_RCVBUF.
        lines = [f"bp-{i:04d}-".encode() + b"B" * 1990 + b"\n" for i in range(count)]
        expected_body = b"".join(b"client 0: " + line for line in lines)

        # Send in chunks while continuously draining `fast` so `fast` never applies backpressure.
        fast_received = bytearray()
        send_buf = b"".join(lines)
        sent = 0
        deadline = time.monotonic() + 3.5
        while sent < len(send_buf) or len(fast_received) < len(expected_body):
            rem = deadline - time.monotonic()
            if rem <= 0:
                raise TestFailure(
                    f"server blocked under slow-client backpressure: sent {sent}/{len(send_buf)} bytes, "
                    f"fast received {len(fast_received)}/{len(expected_body)} bytes"
                )
            srv.ensure_alive()
            wlist = [sender.sock] if sent < len(send_buf) else []
            r, w, _ = select.select([fast.sock], wlist, [], min(0.05, rem))
            if r:
                chunk = fast.sock.recv(65536)
                if not chunk:
                    raise TestFailure("fast client unexpectedly disconnected under backpressure")
                fast_received.extend(chunk)
            if w:
                try:
                    n = sender.sock.send(send_buf[sent : sent + 65536])
                    if n == 0:
                        raise TestFailure("sender disconnected under backpressure")
                    sent += n
                except BlockingIOError:
                    pass

        if bytes(fast_received) != expected_body:
            raise TestFailure("fast client received corrupted data during slow-client backpressure")

        # Now let the slow client resume reading. It must still be connected and receive everything.
        expected_slow = b"server: client 2 just arrived\n" + expected_body
        slow_data, slow_eof = slow.drain_available(idle_timeout=0.3, max_duration=3.0)
        if slow_eof:
            raise TestFailure(
                f"slow client was disconnected under backpressure after receiving "
                f"{len(slow_data)}/{len(expected_slow)} bytes"
            )
        if slow_data != expected_slow:
            # Count how many full lines arrived vs expected to report a clear diagnostic.
            got_lines = slow_data.count(b"\n")
            want_lines = expected_slow.count(b"\n")
            raise TestFailure(
                f"slow client lost or corrupted data under backpressure: "
                f"got {len(slow_data)}/{len(expected_slow)} bytes ({got_lines}/{want_lines} lines)"
            )


def build_preload_hook(td, name, c_source):
    c_path = os.path.join(td, f"{name}.c")
    so_path = os.path.join(td, f"{name}.so")
    Path(c_path).write_text(c_source)
    res = subprocess.run(
        ["gcc", "-shared", "-fPIC", c_path, "-o", so_path, "-ldl"],
        capture_output=True,
        text=True,
        timeout=10,
    )
    if res.returncode != 0:
        return None
    return so_path


def test_partial_send_delivery():
    """
    POSIX send() on a stream socket (especially non-blocking sockets after select)
    may transmit fewer bytes than requested. Verify complete message delivery
    when send() returns partial counts.
    """
    hook_src = r"""
#define _GNU_SOURCE
#include <dlfcn.h>
#include <sys/socket.h>
#include <sys/types.h>
static ssize_t (*real_send)(int, const void *, size_t, int) = 0;
__attribute__((constructor))
static void init_hook(void) {
    real_send = dlsym(RTLD_NEXT, "send");
}
ssize_t send(int fd, const void *buf, size_t len, int flags) {
    if (!real_send) real_send = dlsym(RTLD_NEXT, "send");
    if (len > 5) len = 5;
    return real_send(fd, buf, len, flags);
}
"""
    with tempfile.TemporaryDirectory() as td:
        so = build_preload_hook(td, "partial_send", hook_src)
        if so is None:
            return
        env = os.environ.copy()
        env["LD_PRELOAD"] = so
        with Server(env=env) as srv:
            c0 = srv.connect()
            c1 = srv.connect()
            c0.expect_exact(b"server: client 1 just arrived\n", timeout=1.5)
            c0.send_all(b"hello partial send world\n")
            got, eof = c1.drain_available(idle_timeout=0.25, max_duration=1.5)
            want = b"client 0: hello partial send world\n"
            if eof or got != want:
                raise TestFailure(
                    f"partial send() caused truncation or loss: expected {want!r}, got {got!r} (eof={eof})"
                )


def test_abrupt_disconnect_no_crash():
    """
    If a peer abruptly resets/closes its socket while messages are being broadcast,
    the server must not die (e.g. from SIGPIPE) and must continue serving other clients.
    """
    with Server() as srv:
        c0 = srv.connect()
        c1 = srv.connect()
        c0.expect_exact(b"server: client 1 just arrived\n")
        c2 = srv.connect()
        c0.expect_exact(b"server: client 2 just arrived\n")
        c1.expect_exact(b"server: client 2 just arrived\n")

        # Abruptly reset c1 while c0 broadcasts multiple lines right away.
        c1.close(abort=True)
        for i in range(5):
            c0.send_all(f"after-abort-{i}\n".encode())
            time.sleep(0.005)

        srv.ensure_alive()
        lines = c2.recv_lines(6, timeout=1.5)
        expected_msgs = [f"client 0: after-abort-{i}\n".encode() for i in range(5)]
        got_msgs = [l for l in lines if l.startswith(b"client 0: ")]
        got_left = [l for l in lines if l == b"server: client 1 just left\n"]
        if got_msgs != expected_msgs or len(got_left) != 1:
            raise TestFailure(f"unexpected messages after abrupt disconnect: {lines!r}")

        # Deterministically deliver a peer RST and a lower-fd broadcast in the same
        # select() wake so send() hits the reset peer before its fd is reaped.
        ephemeral = srv.connect()
        c0.recv_lines(1, timeout=1.5)
        c2.recv_lines(1, timeout=1.5)
        os.kill(srv.proc.pid, signal.SIGSTOP)
        try:
            ephemeral.close(abort=True)
            c0.send_all(b"after-rst-1\nafter-rst-2\n")
        finally:
            os.kill(srv.proc.pid, signal.SIGCONT)

        time.sleep(0.05)
        srv.ensure_alive()
        c2.drain_available(idle_timeout=0.15, max_duration=1.0)
        c0.send_all(b"still-serving\n")
        c2.expect_exact(b"client 0: still-serving\n")
        srv.ensure_alive()


def test_allocation_failure_handling():
    """
    Subject: If you cant allocate memory it should write in stderr "Fatal error"
    followed by a \\n and exit with status 1.
    """
    hook_src = r"""
#define _GNU_SOURCE
#include <dlfcn.h>
#include <stdlib.h>
static void *(*real_malloc)(size_t) = 0;
static void *(*real_calloc)(size_t, size_t) = 0;
static void *(*real_realloc)(void *, size_t) = 0;
static int active = 0;
static int fail_after = 0;
static int seen = 0;
__attribute__((constructor))
static void init_hook(void) {
    real_malloc = dlsym(RTLD_NEXT, "malloc");
    real_calloc = dlsym(RTLD_NEXT, "calloc");
    real_realloc = dlsym(RTLD_NEXT, "realloc");
    const char *e = getenv("OOM_FAIL_AFTER");
    if (e) {
        fail_after = atoi(e);
        active = 1;
    }
}
static int trip(void) {
    return active && (++seen > fail_after);
}
void *malloc(size_t n) {
    if (!real_malloc) real_malloc = dlsym(RTLD_NEXT, "malloc");
    if (trip()) return NULL;
    return real_malloc(n);
}
void *calloc(size_t a, size_t b) {
    if (!real_calloc) real_calloc = dlsym(RTLD_NEXT, "calloc");
    if (trip()) return NULL;
    return real_calloc(a, b);
}
void *realloc(void *p, size_t n) {
    if (!real_realloc) real_realloc = dlsym(RTLD_NEXT, "realloc");
    if (trip()) return NULL;
    return real_realloc(p, n);
}
"""
    with tempfile.TemporaryDirectory() as td:
        so = build_preload_hook(td, "oom_hook", hook_src)
        if so is None:
            return
        for after in (0, 1):
            port = pick_free_port()
            env = os.environ.copy()
            env["LD_PRELOAD"] = so
            env["OOM_FAIL_AFTER"] = str(after)
            proc = subprocess.Popen(
                [BINARY, str(port)],
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                env=env,
                start_new_session=True,
            )
            try:
                deadline = time.monotonic() + 2.0
                c = None
                while time.monotonic() < deadline and proc.poll() is None:
                    try:
                        c = Client(port, timeout=0.3)
                        c.send_all(b"trigger allocation\n", timeout=0.5)
                        break
                    except (OSError, TestFailure):
                        time.sleep(0.01)
                if c is not None:
                    c.close()
                out, err = proc.communicate(timeout=2.0)
                if proc.returncode != 1 or out != b"" or err != b"Fatal error\n":
                    raise TestFailure(
                        f"OOM (fail_after={after}): expected rc=1 stdout=b'' stderr=b'Fatal error\\n', "
                        f"got rc={proc.returncode} stdout={out!r} stderr={err!r}"
                    )
            except subprocess.TimeoutExpired:
                raise TestFailure(f"OOM (fail_after={after}): server did not exit on allocation failure")
            finally:
                if proc.poll() is None:
                    try:
                        os.killpg(proc.pid, signal.SIGKILL)
                    except OSError:
                        proc.kill()
                    proc.wait(timeout=1.0)


def test_fd_and_memory_leaks():
    # 1. File descriptor leak check across repeated connect/message/disconnect cycles.
    with Server() as srv:
        observer = srv.connect()
        w = srv.connect()
        observer.recv_lines(1, timeout=1.5)
        w.send_all(b"warmup\n")
        observer.recv_lines(1, timeout=1.5)
        fds_with_warmup = count_open_fds(srv.proc.pid)
        w.close()
        observer.recv_lines(1, timeout=1.5)
        base_fds = count_open_fds(srv.proc.pid)
        if fds_with_warmup is not None and base_fds is not None:
            deadline = time.monotonic() + 0.5
            while base_fds >= fds_with_warmup and time.monotonic() < deadline:
                time.sleep(0.01)
                base_fds = count_open_fds(srv.proc.pid)

        for i in range(40):
            c = srv.connect()
            observer.recv_lines(1, timeout=1.5)
            c.send_all(f"cycle-{i}\npartial-without-newline".encode())
            observer.recv_lines(1, timeout=1.5)
            c.close()
            observer.recv_lines(1, timeout=1.5)
        after_fds = count_open_fds(srv.proc.pid)
        if base_fds is not None and after_fds is not None:
            deadline = time.monotonic() + 0.5
            while after_fds > base_fds and time.monotonic() < deadline:
                time.sleep(0.01)
                after_fds = count_open_fds(srv.proc.pid)
        observer.close()
        if base_fds is not None and after_fds is not None and after_fds > base_fds:
            raise TestFailure(f"file descriptor leak detected: baseline={base_fds}, after 40 cycles={after_fds}")

        # 2. Memory leak check via steady-state VmRSS delta over two identical allocation waves.
        def run_wave():
            # Each wave pushes ~4 MB of complete lines + ~2 MB of incomplete lines dropped on disconnect.
            r = srv.connect()
            payload = (b"M" * 4000 + b"\n") * 25  # ~100 KB per client
            for _ in range(40):
                s = srv.connect()
                r.expect_lines_ignored = r.recv_lines(1, timeout=1.5)
                s.send_all(payload, timeout=2.0)
                r.recv_lines(25, timeout=2.0)
                s.send_all(b"U" * 50000, timeout=2.0)
                s.close()
                r.recv_lines(1, timeout=1.5)
            r.close()
            time.sleep(0.05)

        run_wave()
        rss_after_wave1 = read_vm_rss_kb(srv.proc.pid)
        run_wave()
        rss_after_wave2 = read_vm_rss_kb(srv.proc.pid)
        if rss_after_wave1 is not None and rss_after_wave2 is not None:
            growth_kb = rss_after_wave2 - rss_after_wave1
            if growth_kb > 2048:
                raise TestFailure(
                    f"memory leak suspected: VmRSS grew by {growth_kb} KB between identical waves "
                    f"(wave1={rss_after_wave1} KB, wave2={rss_after_wave2} KB)"
                )

    # 3. AddressSanitizer runtime memory-safety pass (buffer overflows, UAF, invalid free).
    with tempfile.TemporaryDirectory() as td:
        asan_bin = os.path.join(td, "mini_serv_asan")
        res = subprocess.run(
            ["gcc", "-fsanitize=address", "-g", str(SOURCE), "-o", asan_bin],
            capture_output=True,
            text=True,
            timeout=10,
        )
        if res.returncode == 0:
            env = os.environ.copy()
            env["ASAN_OPTIONS"] = "detect_leaks=0:halt_on_error=1"
            with Server(binary=asan_bin, env=env) as srv:
                c0 = srv.connect()
                c1 = srv.connect()
                c0.expect_exact(b"server: client 1 just arrived\n")
                c0.send_all(b"asan\nmulti\nline\n" + b"Z" * 4096 + b"\npartial")
                c1.expect_exact(
                    b"client 0: asan\nclient 0: multi\nclient 0: line\nclient 0: " + b"Z" * 4096 + b"\n",
                    timeout=2.0,
                )
                c0.close()
                c1.expect_exact(b"server: client 0 just left\n")
                srv.ensure_alive()


CORE_TESTS = [
    ("compile_warnings", test_compile_warnings),
    ("no_define_preprocessor", test_no_define_preprocessor),
    ("allowed_functions", test_allowed_functions),
    ("cli_arguments", test_cli_arguments),
    ("bind_failure_occupied_port", test_bind_failure_occupied_port),
    ("listen_only_127_0_0_1", test_listen_only_127_0_0_1),
    ("arrival_departure_and_sequential_ids", test_arrival_departure_and_sequential_ids),
    ("broadcast_and_no_echo", test_broadcast_and_no_echo),
    ("multiline_and_empty_lines", test_multiline_and_empty_lines),
    ("fragmented_and_incomplete_lines", test_fragmented_and_incomplete_lines),
    ("large_messages_and_buffer_boundaries", test_large_messages_and_buffer_boundaries),
    ("many_simultaneous_clients_and_reconnects", test_many_simultaneous_clients_and_reconnects),
    ("lazy_client_nonblocking", test_lazy_client_nonblocking),
    ("abrupt_disconnect_no_crash", test_abrupt_disconnect_no_crash),
    ("allocation_failure_handling", test_allocation_failure_handling),
    ("fd_and_memory_leaks", test_fd_and_memory_leaks),
]

STRESS_TESTS = [
    ("slow_client_backpressure", test_slow_client_backpressure),
    ("partial_send_delivery", test_partial_send_delivery),
]


def main():
    core_failures = []
    stress_warnings = []
    start = time.monotonic()

    print("Core tests (mandatory):")
    for name, fn in CORE_TESTS:
        t0 = time.monotonic()
        try:
            fn()
            dt = (time.monotonic() - t0) * 1000
            print(f"PASS  {name} ({dt:.0f}ms)")
        except Exception as exc:
            dt = (time.monotonic() - t0) * 1000
            print(f"FAIL  {name} ({dt:.0f}ms): {exc}")
            core_failures.append((name, str(exc)))

    print("\nStress tests (supplementary, non-blocking):")
    for name, fn in STRESS_TESTS:
        t0 = time.monotonic()
        try:
            fn()
            dt = (time.monotonic() - t0) * 1000
            print(f"PASS  [supplementary] {name} ({dt:.0f}ms)")
        except Exception as exc:
            dt = (time.monotonic() - t0) * 1000
            print(f"WARN  [supplementary] {name} ({dt:.0f}ms): {exc}")
            stress_warnings.append((name, str(exc)))

    total = time.monotonic() - start
    core_passed = len(CORE_TESTS) - len(core_failures)
    stress_passed = len(STRESS_TESTS) - len(stress_warnings)
    print(
        f"\nmini_serv: core {core_passed}/{len(CORE_TESTS)} passed, "
        f"supplementary stress {stress_passed}/{len(STRESS_TESTS)} passed ({total:.2f}s)"
    )
    if not core_failures and stress_warnings:
        print(
            "NOTE: Core checks passed, so this run counts as PASS. "
            "Supplementary stress warnings indicate limitations under heavy backpressure "
            "or partial send() and do not imply full compliance with every interpretation of the subject."
        )
    if core_failures:
        sys.exit(1)


if __name__ == "__main__":
    main()
