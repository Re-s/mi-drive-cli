import tempfile
import time
import unittest
from pathlib import Path
from mi_drive.gui import GLib, Window, image


class Desktop(unittest.TestCase):
    def setUp(self):
        self.w = Window(None, True)
        self.wait(lambda: self.w.num == 2)

    def tearDown(self):
        self.w.stop()
        self.w.destroy()

    def wait(self, check):
        end = time.monotonic() + 5
        while not check():
            self.assertLess(time.monotonic(), end)
            GLib.MainContext.default().iteration(False)
            time.sleep(.005)

    def test_files(self):
        w = self.w
        row = w.rows.get_row_at_index(0)
        w.rows.select_row(row)
        self.assertTrue(w.actions.get_visible())
        w.open_row(None, row)
        self.wait(lambda: w.num == 2)
        self.assertEqual(len(w.path), 2)
        w.batch('create_folder', ['测试目录'], row.item.id)
        self.wait(lambda: not w.busy)
        w.go(0, query='测试目录')
        self.wait(lambda: w.num == 2)
        item = w.rows.get_row_at_index(0).item
        w.batch('trash', [item])
        self.wait(lambda: not w.busy)
        w.go(2)
        self.wait(lambda: w.num == 2)
        self.assertEqual(w.rows.get_row_at_index(0).item.id, item.id)
        w.batch('restore', [item])
        self.wait(lambda: not w.busy)
        self.assertEqual(w.client.get_info(item.id).name, '测试目录')

    def test_transfer(self):
        w = self.w
        w.go(1)
        with tempfile.TemporaryDirectory() as tmp:
            source = Path(tmp) / '测试.txt'
            source.write_text('round trip')
            up = w.manager.enqueue_upload(str(source))
            self.wait(lambda: not up.active)
            self.assertEqual(up.state, 'done')
            down = w.manager.enqueue_download(up.result, tmp)
            self.wait(lambda: not down.active)
            self.assertEqual(down.state, 'done')
            self.assertNotEqual(Path(down.result_path), source)
            self.assertEqual(source.read_bytes(), Path(down.result_path).read_bytes())

    def test_login(self):
        self.w.login()
        self.assertTrue(self.w.scan.get_sensitive())
        self.assertGreater(image('https://example.org').get_paintable().get_width(), 100)
