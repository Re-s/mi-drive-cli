#!/usr/bin/env python3
"""Linux PTY smoke test for Tab completion; offline demo only, no credentials."""
import errno
import fcntl
import os
from pathlib import Path
import pty
import re
import select
import signal
import sys
import struct
import termios
import tempfile
import time


def main():
    binary = str(Path(sys.argv[1]).resolve())
    with tempfile.TemporaryDirectory(prefix="mi-drive-tab-") as temp:
        folder = Path(temp) / "local space"
        folder.mkdir()
        for name in ("归档a.apk", "归档b.apk"):
            (folder / name).write_bytes(b"apk")
        pid, fd = pty.fork()
        if pid == 0:
            fcntl.ioctl(0, termios.TIOCSWINSZ, struct.pack("HHHH", 40, 120, 0, 0))
            os.execv(binary, [binary, "--demo", "--config-dir", temp, "shell"])
        pending = b""

        def read_until(marker):
            nonlocal pending
            deadline = time.monotonic() + 10
            while time.monotonic() < deadline:
                text = re.sub(r"\x1b\[[0-?]*[ -/]*[@-~]", "", pending.decode("utf-8", "replace"))
                if marker in text:
                    pending = b""
                    return text
                ready, _, _ = select.select([fd], [], [], max(0, deadline - time.monotonic()))
                if ready:
                    try:
                        chunk = os.read(fd, 65536)
                    except OSError as exc:
                        if exc.errno == errno.EIO:
                            break
                        raise
                    if not chunk:
                        break
                    pending += chunk
            raise AssertionError(f"terminal did not produce {marker!r}")

        try:
            read_until('mi-drive:"/"> ')
            os.write(fd, b"hel\t\r")
            read_until("Tab")
            os.write(fd, "cd 工\t\r".encode())
            read_until('mi-drive:"/工作文档"> ')
            os.write(fd, "info 示\t--json\r".encode())
            read_until('"ok":true')
            os.write(fd, ("lcd " + str(Path(temp) / "loc") + "\t\r").encode())
            read_until('mi-drive:"/工作文档"> ')
            os.write(fd, b"lpwd\r")
            read_until(str(folder))
            # Recall two distinct commands, restore an unfinished draft with
            # Down, and edit a recalled command before executing it.
            os.write(fd, b"size bytes\r")
            read_until("文件大小显示： bytes")
            os.write(fd, b"size iec\r")
            read_until("文件大小显示： iec")
            os.write(fd, b"\x1b[A\x1b[A\r")
            read_until("文件大小显示： bytes")
            os.write(fd, b"size human\x1b[A\x1b[B\r")
            read_until("文件大小显示： human")
            os.write(fd, b"\x1b[A\x17iec\r")
            read_until("文件大小显示： iec")
            # Two candidates after a two-rune/four-cell Chinese prefix used to
            # panic in readline's padding calculation. Also exercise selection
            # navigation when the terminal is narrower than a candidate.
            for width in (120, 12):
                fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", 40, width, 0, 0))
                os.kill(pid, signal.SIGWINCH)
                os.write(fd, "upload 归档\t".encode())
                read_until("归档a.apk")
                os.write(fd, b"\t\x1b[B\x07\x15lpwd\r")
                read_until(str(folder))
            os.write(fd, b"exit\r")
            _, status = os.waitpid(pid, 0)
            pid = None
            assert os.waitstatus_to_exitcode(status) == 0
            assert sorted(str(p.relative_to(temp)) for p in Path(temp).rglob("*") if p.is_file()) == [
                "local space/归档a.apk", "local space/归档b.apk"
            ], "shell must not create persistent history files"
            print("PASS: PTY history Up/Down/draft/edit, completion, narrow-terminal navigation, no history file (offline)")
        finally:
            os.close(fd)
            if pid is not None:
                os.kill(pid, signal.SIGTERM)
                os.waitpid(pid, 0)


if __name__ == "__main__":
    main()
