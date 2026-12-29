"""Offline browser smoke test using synthetic controls and local data."""
import runpy
import os
import tempfile
from pathlib import Path
from playwright.sync_api import sync_playwright

web = runpy.run_path(str(Path(__file__).resolve().parents[1] / 'cmd/mi-drive-cli/web.py'))
fixture = '''<meta charset=utf-8><div class="bread-test"><a href="#">全部文件</a></div>
<a href="#" onclick="document.querySelector('div').appendChild(this)">tmp</a>
<div class="part-test name-part-test"><div>demo.txt</div><a title="下载" download="demo.txt" href="data:text/plain,hello">下载</a></div>
<input type="file" onchange="document.querySelector('.part-test div').textContent=this.files[0].name">
<input type="file" webkitdirectory>'''
with tempfile.TemporaryDirectory() as tmp, sync_playwright() as pw:
    exe = pw.chromium.executable_path if os.path.isfile(pw.chromium.executable_path) else '/usr/bin/microsoft-edge'
    b = pw.chromium.launch(executable_path=exe, chromium_sandbox=True, headless=True)
    p = b.new_page()
    p.route('**/*', lambda r: r.fulfill(content_type='text/html', body=fixture))
    assert web['wait_for_drive'](p.context,p) is p
    parts = web['navigate'](p,'tmp')
    path = Path(tmp) / 'upload.txt'
    web['transfer'](p,dict(op='download',name='demo.txt',local=str(path)),parts,None)
    assert path.read_bytes() == b'hello'
    web['transfer'](p,dict(op='upload',name=path.name,local=str(path)),parts,lambda: True)
    assert p.locator('input').first.evaluate('e=>e.files[0].size') == 5
    try:
        web['check_page'](p,['wrong'])
    except ValueError:
        pass
    else:
        raise AssertionError('wrong folder accepted')
    p.set_content('<button>使用小米账号登录</button>')
    assert web['needs_login'](p)
    p.set_content('<div>请通过小米设备授权。</div>')
    try:
        web['check_interaction'](p, {'visible': False})
    except SystemExit as e:
        assert e.code == 4
    else:
        raise AssertionError('missing authorization prompt')
    b.close()
