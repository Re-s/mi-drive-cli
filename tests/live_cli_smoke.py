#!/usr/bin/env python3
"""Opt-in live acceptance test. Writes ONLY newly created fixture objects.

MI_DRIVE_LIVE_TEST=1 python3 tests/live_cli_smoke.py /absolute/path/to/mi-drive-cli
Never prints signed URLs, credentials or raw service errors. Default unit tests
do not run this file. Needs an already logged-in CLI and network access.
"""
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import urllib.request
import uuid


def main():
    if os.environ.get("MI_DRIVE_LIVE_TEST") != "1":
        raise SystemExit("Opt in with MI_DRIVE_LIVE_TEST=1; this writes test objects to your cloud drive")
    binary = str(Path(sys.argv[1]).resolve())
    name = "__cli_acceptance_" + uuid.uuid4().hex[:12]
    remote = "/" + name
    checks = []
    root_id = None

    def call(*args, ok=True):
        proc = subprocess.run([binary, *args, "--json"], capture_output=True, text=True, timeout=180)
        try:
            result = json.loads(proc.stdout)
        except Exception:
            raise RuntimeError(f"{args[0]} did not return JSON (details suppressed)") from None
        if (proc.returncode == 0) != ok or result.get("ok") != ok:
            failure = result.get("failure") or {}
            raise RuntimeError(f"{args[0]} failed expectation; reason={failure.get('reason')}, code={failure.get('code')}")
        return result.get("results") or []

    def passed(label):
        checks.append(label)
        print(json.dumps({"passed": label}), flush=True)

    with tempfile.TemporaryDirectory(prefix="mi-drive-acceptance-") as temp:
        local = Path(temp)
        try:
            for cmd in ["login", "logout", "status", "quota", "ls", "info", "search", "mkdir", "rename", "mv", "cp", "rm", "trash", "upload", "download", "link", "shell", "version", "help"]:
                proc = subprocess.run([binary, cmd, "--help"], capture_output=True, text=True, timeout=10)
                assert proc.returncode == 0 and cmd in proc.stdout
            proc = subprocess.run([binary, "--version"], capture_output=True, text=True, timeout=10)
            assert proc.returncode == 0 and proc.stdout.startswith("mi-drive-cli ")
            passed("all exposed command help and version")
            call("status"); call("quota"); passed("status/quota live authentication")
            root_id = call("mkdir", remote)[0]["id"]
            call("mkdir", "-p", remote + "/nested/child")
            call("mkdir", remote + "/dest")
            passed("mkdir and mkdir -p")
            payload = os.urandom((4 << 20) + 31)
            source = local / "fixture space.bin"
            source.write_bytes(payload)
            uploaded = call("upload", str(source), "--to", remote, "--name", "fixture.bin")[0]
            file_id = uploaded["id"]
            assert uploaded["size"] == len(payload)
            assert uploaded["sha1"].lower() == hashlib.sha1(payload).hexdigest()
            passed("upload two blocks and verify metadata")
            for flags in [[], ["--fast"]]:
                rows = call("ls", remote, *flags)
                assert any(row["id"] == file_id for row in rows)
            assert call("info", "id:" + file_id)[0]["size"] == len(payload)
            assert any(row["id"] == root_id for row in call("search", name))
            passed("ls/ls --fast/info/search")
            link = call("link", "id:" + file_id)[0]
            request = urllib.request.Request(link["url"], headers={"Range": "bytes=0-15"})
            with urllib.request.urlopen(request, timeout=30) as response:
                assert response.read(16) == payload[:16]
                range_supported = response.status == 206
            passed("temporary link works without cookies; range=" + str(range_supported))
            target = local / "download.bin"
            call("download", "id:" + file_id, "-o", str(target))
            assert hashlib.sha256(target.read_bytes()).digest() == hashlib.sha256(payload).digest()
            call("download", "id:" + file_id, "-o", str(target), ok=False)
            call("download", "id:" + file_id, "-o", str(target), "--overwrite")
            passed("download SHA-256/refuse overwrite/explicit overwrite")
            call("rename", "id:" + file_id, "renamed.bin")
            assert call("info", "id:" + file_id)[0]["name"] == "renamed.bin"
            call("cp", "id:" + file_id, remote + "/dest")
            assert len(call("ls", remote + "/dest", "--fast")) == 1
            call("mv", "id:" + file_id, remote + "/nested/child")
            assert call("info", remote + "/nested/child/renamed.bin")[0]["id"] == file_id
            passed("rename/cp/mv")
            tree = local / "tree"
            (tree / "sub").mkdir(parents=True)
            (tree / "one.txt").write_text("one\n")
            (tree / "sub" / "two.txt").write_text("two\n")
            call("upload", "-r", str(tree), "--to", remote)
            call("download", remote + "/tree", "-O", str(local / "recursive"))
            assert (local / "recursive/tree/one.txt").read_text() == "one\n"
            assert (local / "recursive/tree/sub/two.txt").read_text() == "two\n"
            passed("recursive upload/download")
            shell = subprocess.run([binary, "shell"], input=f'cd {remote}\npwd\nls --json\ncd nested\ncd ..\ncd -\nlink ../dest/renamed.bin --json\nexit\n', capture_output=True, text=True, timeout=90)
            assert shell.returncode == 0 and not shell.stderr and remote in shell.stdout
            assert '"action":"link"' in shell.stdout
            passed("live shell cd/pwd/relative ls/cd -/link/exit")
            call("rm", "id:" + file_id)
            assert any(row["id"] == file_id for row in call("trash", "list"))
            call("trash", "restore", file_id)
            assert call("info", "id:" + file_id)[0]["id"] == file_id
            call("rm", "id:" + file_id)
            call("trash", "purge", file_id, ok=False)
            call("trash", "purge", file_id, "--yes")
            passed("rm/trash list/restore/purge confirmation/purge own fixture")
            config = local / "logout-config"
            config.mkdir()
            (config / "auth.json").write_text('{"userId":"fixture"}')
            call("logout", "--config-dir", str(config))
            assert not (config / "auth.json").exists()
            passed("logout removes only isolated local fixture credentials")
            empty = local / "empty.bin"
            empty.touch()
            call("upload", str(empty), "--to", remote, ok=False)
            symlink = local / "symlink.bin"
            symlink.symlink_to(source)
            call("upload", str(symlink), "--to", remote, ok=False)
            call("link", remote, ok=False)
            passed("reject empty upload/symlink upload/folder link")
            call("e2ee", "status", ok=False)
            call("upload", str(source), "--web", ok=False)
            passed("E2EE/web entries disabled")
        finally:
            if root_id:
                # Folder removal creates trash records for its files, not its
                # own folder ID. Collect proven fixture IDs before removing it.
                owned_files = []

                def collect(folder):
                    for row in call("ls", "id:" + folder, "--fast"):
                        if row["type"] == "folder":
                            collect(row["id"])
                        else:
                            owned_files.append(row["id"])

                collect(root_id)
                call("rm", "id:" + root_id)
                trash_ids = {row["id"] for row in call("trash", "list")}
                for file_id in owned_files:
                    if file_id in trash_ids:
                        call("trash", "purge", file_id, "--yes")
                passed("cleanup only the newly created test directory")
    print(json.dumps({"ok": True, "checks": checks, "manual_pending": ["interactive QR login", "25 GiB+ live transfer", "all pagination/error edge cases"]}))


if __name__ == "__main__":
    main()
