"""通过站点回环接口使用原生终端，不在参数或历史中记录口令。"""
import argparse
import getpass
import http.client
import os
import select
import signal
import sys
import termios
import threading
import tty


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("port", type=int, choices=range(1024, 65536), metavar="PORT")
    port = parser.parse_args().port
    if not sys.stdin.isatty() or not sys.stdout.isatty():
        parser.error("需要交互式终端")
    headers = {"Origin": f"http://127.0.0.1:{port}", "X-Site-Key": getpass.getpass("站点口令 ")}
    done = threading.Event()
    resized = threading.Event()
    resized.set()

    def post(path, data=b"", extra=None):
        conn = http.client.HTTPConnection("127.0.0.1", port, timeout=None if path == "/stream" else 8)
        try:
            conn.request("POST", path, data, headers | (extra or {}))
            resp = conn.getresponse()
            if resp.status not in (200, 204):
                raise RuntimeError("站点拒绝请求")
            if path == "/stream":
                while chunk := resp.read1(8192):
                    sys.stdout.buffer.write(chunk)
                    sys.stdout.buffer.flush()
            else:
                resp.read()
        finally:
            conn.close()

    def stream():
        try:
            post("/stream")
        finally:
            done.set()

    saved = termios.tcgetattr(0)
    signal.signal(signal.SIGWINCH, lambda *_: resized.set())
    try:
        tty.setraw(0)
        threading.Thread(target=stream, daemon=True).start()
        while not done.wait(0.02):
            if resized.is_set():
                resized.clear()
                cols, rows = os.get_terminal_size()
                try:
                    post("/resize", extra={"X-Cols": str(cols), "X-Rows": str(rows)})
                except RuntimeError:
                    resized.set()
                    done.wait(0.2)
                    continue
            if select.select([0], [], [], 0.05)[0]:
                data = os.read(0, 4096)
                if not data:
                    break
                post("/input", data)
    finally:
        termios.tcsetattr(0, termios.TCSADRAIN, saved)


if __name__ == "__main__":
    main()
