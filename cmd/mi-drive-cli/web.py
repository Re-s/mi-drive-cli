"""Drive the official site. No cookie, storage or network interception."""
import json
import os
import shutil
import sys
import time
from pathlib import Path
from urllib.parse import urlsplit


def check_page(page, parts):
    url = urlsplit(page.url)
    if url.scheme != 'https' or url.netloc != 'i.mi.com' or url.path.rstrip('/') not in ('/drive', '/drive/h5'):
        raise ValueError('unexpected page')
    crumbs = page.locator('[class^="bread-"] a').all_inner_texts()
    if crumbs != ['全部文件', *parts]:
        raise ValueError('unexpected directory')


def navigate(page, folder):
    crumbs = page.locator('[class^="bread-"] a')
    crumbs.first.wait_for(timeout=300000)
    parts = []
    check_page(page, parts)
    for name in folder.split('/') if folder else []:
        page.get_by_role('link', name=name, exact=True).click(timeout=30000)
        parts.append(name)
        crumbs.nth(len(parts)).wait_for()
        check_page(page, parts)
    return parts


def check_interaction(page, job):
    if not job.get('visible') and (needs_login(page) or
            page.get_by_text('请通过小米设备授权', exact=False).first.is_visible() or
            page.locator('input[autocomplete="one-time-code"]').first.is_visible()):
        sys.exit(4)


def transfer(page, job, parts, confirm):
    check_page(page, parts)
    check_interaction(page, job)
    name = job['name']
    row = page.locator('[class*=" name-part-"]').filter(has=page.get_by_text(name, exact=True))
    if job['op'] == 'download':
        row.hover(timeout=30000)
        downloads = []
        def received(download):
            downloads.append(download)
        page.on('download', received)
        try:
            row.locator('[title="下载"]').click(timeout=15000)
            deadline = time.monotonic() + 3600
            while not downloads:
                check_interaction(page, job)
                if time.monotonic() >= deadline:
                    raise TimeoutError('download')
                page.wait_for_timeout(500)
            downloads[0].save_as(job['local'])
        finally:
            page.remove_listener('download', received)
    else:
        if not confirm():
            raise ValueError('cancelled')
        check_page(page, parts)
        if row.count():
            raise ValueError('duplicate')
        page.locator('input[type=file]:not([webkitdirectory])').set_input_files(job['local'])
        deadline = time.monotonic() + 14400
        while not row.is_visible():
            check_interaction(page, job)
            if time.monotonic() >= deadline:
                raise TimeoutError('upload')
            page.wait_for_timeout(1000)


def approve(job):
    if job['visible']:
        print('请确认浏览器中的账号和目标目录正确。', file=sys.stderr)
    else:
        print('使用独立浏览器中已登录的账号。如需核对账号，请取消并加 --show-browser。', file=sys.stderr)
    print('上传至', repr('/' + '/'.join(filter(None, (job['dir'],job['name'])))), '输入 yes 确认：', file=sys.stderr, flush=True)
    with open('/dev/tty', encoding='utf8') as tty:
        return tty.readline().strip() == 'yes'


def needs_login(page):
    site = urlsplit(page.url)
    return site.hostname == 'account.xiaomi.com' or (site.hostname == 'i.mi.com' and
        page.get_by_role('button', name='使用小米账号登录').first.is_visible())


def wait_for_drive(browser, page, visible=False):
    from playwright.sync_api import Error
    deadline = time.monotonic() + (300 if visible else 45)
    try:
        page.goto('https://i.mi.com/drive/h5', wait_until='domcontentloaded', timeout=60000)
    except Error:
        if not page.is_closed() or not browser.pages:
            raise
    while time.monotonic() < deadline:
        pages = browser.pages
        if not pages:
            raise ValueError('browser closed')
        for candidate in reversed(pages):
            try:
                if candidate.url.startswith('https://i.mi.com/drive') and candidate.locator('[class^="bread-"] a').first.is_visible():
                    return candidate
                if not visible and needs_login(candidate):
                    sys.exit(4)
            except Error:
                if not candidate.is_closed():
                    raise
        try:
            pages[-1].wait_for_timeout(500)
        except Error:
            if not pages[-1].is_closed():
                raise
    raise TimeoutError('drive not ready')


def main():
    from playwright.sync_api import sync_playwright
    job = json.load(sys.stdin)
    os.environ['PLAYWRIGHT_BROWSERS_PATH'] = '0'
    profile = Path(job['profile'])
    profile.mkdir(mode=0o700, parents=True, exist_ok=True)
    if profile.is_symlink() or profile.stat().st_uid != os.getuid() or profile.stat().st_mode & 0o077:
        raise ValueError('unsafe browser directory')
    with sync_playwright() as pw:
        exe = pw.chromium.executable_path
        if not Path(exe).is_file():
            exe = next((shutil.which(n) for n in ('microsoft-edge', 'chromium', 'google-chrome') if shutil.which(n)), None)
        if not exe:
            sys.exit(3)
        browser = pw.chromium.launch_persistent_context(str(profile), executable_path=exe,
            headless=not job['visible'], chromium_sandbox=True, accept_downloads=True, locale='zh-CN')
        try:
            page = browser.pages[0] if browser.pages else browser.new_page()
            if job['visible']:
                print('请在独立窗口登录同一小米账号并进入云盘根目录。设备授权仅在官方网页完成。',file=sys.stderr)
            page = wait_for_drive(browser, page, job['visible'])
            print('已找到云盘页面，正在定位目录。', file=sys.stderr)
            parts = navigate(page, job['dir'])
            print('目录已核对，准备传输。', file=sys.stderr)
            transfer(page, job, parts, lambda: approve(job))
            print('网页操作结束，正在核对文件。', file=sys.stderr)
        finally:
            browser.close()


if __name__ == '__main__':
    try:
        main()
    except ImportError:
        sys.exit(3)
    except Exception as exc:
        print('网页操作中止：', type(exc).__name__, file=sys.stderr)
        sys.exit(1)
