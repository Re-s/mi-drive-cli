import io
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from mi_drive import cli
from mi_drive.auth import QRLogin
from mi_drive.mock import DemoClient


class CliTestCase(unittest.TestCase):
    def setUp(self):
        self.parser = cli.build_parser()

    def run_cli(self, argv, *, client=None):
        args = self.parser.parse_args(argv)
        out, err = io.StringIO(), io.StringIO()
        code = cli.run(args, client=client, out=out, err=err)
        return code, out.getvalue(), err.getvalue()

    def test_global_options_before_and_after_command(self):
        args = self.parser.parse_args(["--json", "--demo", "ls", "/", "--limit", "5"])
        self.assertTrue(args.json)
        self.assertTrue(args.demo)
        self.assertEqual(args.command, "ls")
        self.assertEqual(args.limit, 5)
        args = self.parser.parse_args(["ls", "--json", "--demo", "--log-file", "/tmp/x.log"])
        self.assertTrue(args.json)
        self.assertTrue(args.demo)
        self.assertEqual(args.log_file, "/tmp/x.log")
        self.assertEqual(self.parser.parse_args([]).command, None)

    def test_demo_ls_and_json(self):
        code, out, err = self.run_cli(["--demo", "ls"])
        self.assertEqual(code, 0)
        self.assertIn("工作文档", out)
        self.assertIn("共 9 项", err)

        code, out, err = self.run_cli(["--demo", "ls", "工作文档", "--json"])
        self.assertEqual(code, 0)
        payload = json.loads(out)
        self.assertEqual(payload["path"], "/工作文档")
        self.assertTrue(all(item["parent_id"] == payload["id"] for item in payload["items"]))
        names = {item["name"] for item in payload["items"]}
        self.assertIn("会议纪要", names)

    def test_resolve_by_id_and_missing_path(self):
        code, out, err = self.run_cli(["--demo", "info", "id:1005", "--json"])
        self.assertEqual(code, 0)
        self.assertEqual(json.loads(out)["name"], "会议纪要")

        code, out, err = self.run_cli(["--demo", "ls", "不存在"])
        self.assertEqual(code, 1)
        self.assertIn("找不到远程路径", err)

    def test_quota_and_status(self):
        code, out, err = self.run_cli(["--demo", "quota", "--json"])
        self.assertEqual(code, 0)
        payload = json.loads(out)
        self.assertEqual(payload["total"], 2048 * 1024**3)
        self.assertGreater(payload["percent"], 0)

        with tempfile.TemporaryDirectory() as tmp:
            code, out, err = self.run_cli(["status", "--json", "--config-dir", tmp])
            self.assertEqual(code, 1)
            payload = json.loads(out)
            self.assertFalse(payload["logged_in"])
            self.assertEqual(payload["config"], str(Path(tmp) / "auth.json"))

            code, out, err = self.run_cli(["logout", "--json", "--config-dir", tmp])
            self.assertEqual(code, 0)
            self.assertFalse(json.loads(out)["removed"])

    def test_mkdir_upload_download_roundtrip(self):
        client = DemoClient()
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            source = root / "src"
            (source / "sub").mkdir(parents=True)
            (source / "a.txt").write_text("alpha", encoding="utf-8")
            (source / "sub" / "b.txt").write_text("beta", encoding="utf-8")

            code, out, err = self.run_cli(["mkdir", "-p", "/cli/测试"], client=client)
            self.assertEqual(code, 0)
            self.assertIn("已创建文件夹：/cli/测试", out)

            code, out, err = self.run_cli(
                ["upload", str(source), "--to", "/cli/测试", "-r", "--json"], client=client
            )
            self.assertEqual(code, 0, err)
            payload = json.loads(out)
            self.assertEqual(payload["errors"], [])
            self.assertEqual(
                {record["remote"] for record in payload["uploaded"]},
                {"/cli/测试/src/a.txt", "/cli/测试/src/sub/b.txt"},
            )

            local_file = root / "single.txt"
            local_file.write_text("single", encoding="utf-8")
            code, out, err = self.run_cli(
                ["upload", str(local_file), "--to", "/cli/测试", "--name", "改名.txt"], client=client
            )
            self.assertEqual(code, 0, err)
            self.assertIn("已上传", out)

            code, out, err = self.run_cli(["ls", "/cli/测试", "--json"], client=client)
            names = {item["name"] for item in json.loads(out)["items"]}
            self.assertEqual(names, {"src", "改名.txt"})

            dest = root / "downloads"
            code, out, err = self.run_cli(
                ["download", "/cli/测试/改名.txt", "-O", str(dest)], client=client
            )
            self.assertEqual(code, 0, err)
            downloaded = dest / "改名.txt"
            self.assertTrue(downloaded.is_file())
            self.assertIn("已下载", out)

            code, out, err = self.run_cli(
                ["download", "/cli/测试/改名.txt", "-O", str(dest)], client=client
            )
            self.assertEqual(code, 1)
            self.assertIn("已存在", err)

            code, out, err = self.run_cli(
                ["download", "/cli/测试/改名.txt", "-O", str(dest), "--overwrite"], client=client
            )
            self.assertEqual(code, 0, err)

            folder_dest = root / "tree"
            code, out, err = self.run_cli(
                ["download", "/cli/测试/src", "-O", str(folder_dest)], client=client
            )
            self.assertEqual(code, 0, err)
            self.assertTrue((folder_dest / "src" / "sub" / "b.txt").is_file())

    def test_upload_validation_errors(self):
        client = DemoClient()
        with tempfile.TemporaryDirectory() as tmp:
            code, out, err = self.run_cli(["upload", str(Path(tmp) / "missing.txt")], client=client)
            self.assertEqual(code, 1)
            self.assertIn("本地路径不存在", err)

            empty = Path(tmp) / "empty.txt"
            empty.write_bytes(b"")
            code, out, err = self.run_cli(["upload", str(empty)], client=client)
            self.assertEqual(code, 1)
            self.assertIn("空文件", err)

            folder = Path(tmp) / "folder"
            folder.mkdir()
            (folder / "x.txt").write_text("x", encoding="utf-8")
            code, out, err = self.run_cli(["upload", str(folder)], client=client)
            self.assertEqual(code, 1)
            self.assertIn("-r", err)

            code, out, err = self.run_cli(
                ["upload", str(empty), str(empty), "--name", "x.txt"], client=client
            )
            self.assertEqual(code, 1)
            self.assertIn("--name", err)

    def test_rename_move_copy_trash_restore_purge(self):
        client = DemoClient()
        code, out, err = self.run_cli(["mkdir", "/临时"], client=client)
        self.assertEqual(code, 0, err)
        code, out, err = self.run_cli(["rename", "/临时", "新名字"], client=client)
        self.assertEqual(code, 0, err)
        self.assertIn("已重命名", out)

        code, out, err = self.run_cli(["mkdir", "/目标"], client=client)
        self.assertEqual(code, 0, err)
        code, out, err = self.run_cli(["mv", "/新名字", "/目标"], client=client)
        self.assertEqual(code, 0, err)
        self.assertIn("已移动", out)
        code, out, err = self.run_cli(["cp", "/目标/新名字", "/"], client=client)
        self.assertEqual(code, 0, err)
        self.assertIn("已复制", out)

        code, out, err = self.run_cli(["rm", "/目标/新名字"], client=client)
        self.assertEqual(code, 0, err)
        self.assertIn("已移至最近删除", out)

        code, out, err = self.run_cli(["trash", "--json"], client=client)
        self.assertEqual(code, 0)
        items = json.loads(out)["items"]
        self.assertTrue(any(item["name"] == "新名字" for item in items))

        item_id = next(item["id"] for item in items if item["name"] == "新名字")
        code, out, err = self.run_cli(["trash", "restore", item_id], client=client)
        self.assertEqual(code, 0, err)
        self.assertIn("已恢复", out)

        code, out, err = self.run_cli(["rm", "/新名字"], client=client)
        self.assertEqual(code, 0, err)
        code, out, err = self.run_cli(["trash", "--json"], client=client)
        item_id = next(
            item["id"] for item in json.loads(out)["items"] if item["name"] == "新名字"
        )
        code, out, err = self.run_cli(["trash", "purge", item_id], client=client)
        self.assertEqual(code, 1)
        self.assertIn("--yes", err)
        code, out, err = self.run_cli(["trash", "purge", item_id, "--yes"], client=client)
        self.assertEqual(code, 0, err)
        self.assertIn("已彻底删除", out)

        code, out, err = self.run_cli(["trash", "purge", "--yes", "not-exist"], client=client)
        self.assertEqual(code, 1)
        self.assertIn("错误", err)

    def test_login_shows_qr_and_saves_without_printing_url(self):
        class FakeService:
            def __init__(self, config_dir=None):
                self.auth_path = Path(config_dir or "/tmp") / "auth.json"

            def start_qr(self):
                return QRLogin(
                    qr_url="https://example.invalid/qr",
                    login_url="https://example.invalid/login?secret=1",
                    poll_url="https://example.invalid/poll?secret=2",
                    device_id="dev",
                    timeout=30,
                )

            def poll_qr(self, qr):
                return {"userId": "42", "passToken": "SECRET", "serviceToken": "TOKEN"}

        shown = []
        argv = ["login", "--json", "--config-dir", "/tmp/config"]
        with (
            patch.object(cli, "AuthService", FakeService),
            patch.object(cli, "_show_qr", side_effect=lambda data, stream: shown.append(data)),
        ):
            code, out, err = self.run_cli(argv)
        self.assertEqual(code, 0, err)
        self.assertEqual(shown, ["https://example.invalid/login?secret=1"])
        payload = json.loads(out)
        self.assertEqual(payload["user_id"], "42")
        self.assertTrue(payload["auto_refresh"])
        # JSON 输出中不包含任何令牌或扫码地址。
        for secret in ("SECRET", "TOKEN", "example.invalid"):
            self.assertNotIn(secret, out)
        self.assertIn("扫描二维码", err)

    def test_cli_runs_headless_without_display(self):
        env = dict(os.environ)
        env.pop("DISPLAY", None)
        env.pop("WAYLAND_DISPLAY", None)
        env["GTK_A11Y"] = "none"
        env["MI_DRIVE_DEBUG"] = "0"
        result = subprocess.run(
            [sys.executable, "-m", "mi_drive", "--demo", "--json", "ls", "/"],
            cwd=Path(__file__).resolve().parent.parent,
            env=env,
            capture_output=True,
            text=True,
            timeout=30,
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(json.loads(result.stdout)["path"], "/")
        self.assertEqual(result.stderr, "")


if __name__ == "__main__":
    unittest.main()
