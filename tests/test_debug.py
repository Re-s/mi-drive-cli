import io
import logging
import stat
import subprocess
import sys
import tempfile
import time
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

from mi_drive.__main__ import build_parser
from mi_drive.auth import AuthService
from mi_drive.client import MiDriveClient
from mi_drive.debug import debug_enabled, debug_log_path, recent_logs, setup_debug
from mi_drive.gui import Gtk, GLib, Window


class DebugLoggingTests(unittest.TestCase):
    def tearDown(self):
        setup_debug(False)

    def test_disabled_by_default(self):
        setup_debug(False)
        log = logging.getLogger("mi_drive.test")
        log.debug("隐藏的调试日志")
        log.info("隐藏的信息日志")
        log.warning("隐藏的警告日志")
        self.assertFalse(debug_enabled())
        self.assertIsNone(debug_log_path())
        self.assertEqual(recent_logs(), [])

    def test_enabled_writes_memory_terminal_and_private_file(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "logs" / "debug.log"
            with patch("sys.stderr", new_callable=io.StringIO) as stderr:
                configured = setup_debug(True, path)
                log = logging.getLogger("mi_drive.test")
                log.info("运行时调试 %s", "hello")
                self.assertEqual(configured, path)
                self.assertTrue(debug_enabled())
                self.assertEqual(debug_log_path(), path)
                self.assertIn("运行时调试 hello", "\n".join(recent_logs()))
                self.assertIn("运行时调试 hello", stderr.getvalue())
                self.assertIn("运行时调试 hello", path.read_text(encoding="utf-8"))
                self.assertEqual(stat.S_IMODE(path.stat().st_mode), 0o600)
                setup_debug(False)
            log.info("关闭后不应记录")
            self.assertFalse(debug_enabled())
            self.assertEqual(recent_logs(), [])
            self.assertNotIn("关闭后不应记录", path.read_text(encoding="utf-8"))

    def test_api_debug_log_does_not_leak_secrets(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "debug.log"
            setup_debug(True, path)
            client = MiDriveClient(
                AuthService(tmp),
                {
                    "userId": "12345",
                    "serviceToken": "SECRET_SERVICE_TOKEN",
                    "passToken": "SECRET_PASS_TOKEN",
                    "serviceTokenIssuedAtMs": 9_999_999_999_999,
                },
            )
            fake_response = SimpleNamespace(
                status_code=200,
                text='{"code":0,"data":{"ok":true}}',
                cookies={},
                url="https://i.mi.com/status/alldetail",
            )
            with (
                patch.object(client, "_keepalive_locked"),
                patch("mi_drive.client.requests.request", return_value=fake_response),
            ):
                client._request(
                    "GET",
                    "/status/alldetail",
                    params={"q": "SECRET_QUERY_VALUE"},
                    form={"data": "SECRET_FORM_VALUE"},
                )
            logs = "\n".join(recent_logs()) + path.read_text(encoding="utf-8")
            self.assertIn("GET /status/alldetail", logs)
            self.assertIn("HTTP 200", logs)
            for secret in (
                "SECRET_SERVICE_TOKEN",
                "SECRET_PASS_TOKEN",
                "SECRET_QUERY_VALUE",
                "SECRET_FORM_VALUE",
            ):
                self.assertNotIn(secret, logs)

    def test_cli_accepts_debug_flags(self):
        parser = build_parser()
        args = parser.parse_args(["--demo", "--debug", "--log-file", "/tmp/mi-drive-test.log"])
        self.assertTrue(args.demo)
        self.assertTrue(args.debug)
        self.assertEqual(args.log_file, "/tmp/mi-drive-test.log")
        self.assertEqual(parser.parse_args([]).debug, False)
        result = subprocess.run(
            [sys.executable, "-m", "mi_drive", "--help"],
            cwd=Path(__file__).resolve().parent.parent,
            capture_output=True,
            text=True,
            timeout=20,
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("--debug", result.stdout)
        self.assertIn("--log-file", result.stdout)


class DebugWindowTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        setup_debug(True, Path(self.tmp.name) / "debug.log")
        logging.getLogger("mi_drive.test").info("界面日志第一条")
        self.window = Window(None, True)
        self.wait(lambda: self.window.num == 2)

    def tearDown(self):
        self.window.stop()
        self.window.destroy()
        setup_debug(False)
        self.tmp.cleanup()

    def wait(self, check):
        end = time.monotonic() + 5
        while not check():
            self.assertLess(time.monotonic(), end)
            GLib.MainContext.default().iteration(False)
            time.sleep(0.005)

    def debug_text(self):
        buffer = self.window.debug_view.get_buffer()
        return buffer.get_text(buffer.get_start_iter(), buffer.get_end_iter(), True)

    def test_live_debug_window_and_clear(self):
        window = self.window
        window.show_debug()
        self.assertIsNotNone(window.debug_window)
        GLib.MainContext.default().iteration(False)
        self.assertIn("界面日志第一条", self.debug_text())
        logging.getLogger("mi_drive.test").info("界面日志第二条")
        window.refresh_debug()
        self.assertIn("界面日志第二条", self.debug_text())
        window.clear_debug_logs()
        self.assertIn("暂无调试日志", self.debug_text())
        window.close_debug_window()
        self.assertIsNone(window.debug_window)
