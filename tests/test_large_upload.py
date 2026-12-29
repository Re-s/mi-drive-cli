import json
import tempfile
import threading
import unittest
from pathlib import Path
from unittest.mock import patch

from mi_drive.auth import AuthService
from mi_drive.client import BLOCK_SIZE, MiDriveClient
from mi_drive.errors import CancelledError
from mi_drive.mock import DemoClient
from mi_drive.models import Item


class LargeUploadTests(unittest.TestCase):
    def test_client_accepts_file_over_4gib(self):
        size = 5 * 1024**3 + 12345
        full, remainder = divmod(size, BLOCK_SIZE)
        blocks = [
            {"sha1": "a" * 40, "md5": "b" * 32, "size": BLOCK_SIZE}
            for _ in range(full)
        ]
        if remainder:
            blocks.append({"sha1": "c" * 40, "md5": "d" * 32, "size": remainder})

        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "large.bin"
            with open(path, "wb") as f:
                f.truncate(size)  # 稀疏文件，不实际占用 5 GiB 磁盘
            client = MiDriveClient(
                AuthService(tmp),
                {"userId": "1", "serviceToken": "token", "serviceTokenIssuedAtMs": 1},
            )
            whole_sha1 = "e" * 40
            with (
                patch.object(client, "_hash_blocks", return_value=(whole_sha1, blocks)) as hasher,
                patch.object(client, "_request", return_value={"exists": True, "id": "42"}) as request,
                patch.object(
                    client,
                    "_verify_upload",
                    return_value=Item(id="42", name="large.bin", size=size, sha1=whole_sha1),
                ),
            ):
                item = client.upload(path)

            self.assertEqual(item.size, size)
            hasher.assert_called_once()
            form = request.call_args.kwargs["form"]
            metadata = json.loads(form["data"])
            kss = json.loads(form["kss"])
            self.assertEqual(metadata["size"], size)
            self.assertEqual(kss["splitSize"], BLOCK_SIZE)
            self.assertEqual(kss["block_infos"], blocks)
            self.assertEqual(len(kss["block_infos"]), full + bool(remainder))

    def test_demo_no_longer_rejects_over_4gib_before_uploading(self):
        size = 4 * 1024**3 + 1
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "large-demo.bin"
            with open(path, "wb") as f:
                f.truncate(size)
            cancel = threading.Event()
            cancel.set()
            # 如果还有大小预检查会抛 StorageError；现在应进入读取阶段并立即响应取消。
            with self.assertRaises(CancelledError):
                DemoClient().upload(path, cancel_event=cancel)


if __name__ == "__main__":
    unittest.main()
