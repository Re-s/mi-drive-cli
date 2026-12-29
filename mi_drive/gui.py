import logging
import threading
from pathlib import Path

import gi
gi.require_version('Gtk', '4.0')
from gi.repository import Gtk, Gdk, GLib, Gio, Pango
from . import APP_ID, __version__
from .auth import AuthService
from .client import MiDriveClient
from .debug import clear_logs, debug_enabled, debug_log_path, recent_logs, setup_debug
from .errors import MiDriveError
from .mock import DemoClient
from .names import format_size, format_time, validate_name
from .tasks import TransferManager, DONE
from .vendor.qrcode import QRCode

log = logging.getLogger(__name__)


class TemporaryAuth(AuthService):
    def save(self, auth):
        # No session persistence in the desktop application.
        pass


def box(*children, vertical=False, style=None):
    w = Gtk.Box(orientation=Gtk.Orientation.VERTICAL if vertical else Gtk.Orientation.HORIZONTAL, spacing=10)
    if style:
        w.add_css_class(style)
    for child in children:
        w.append(child)
    return w


def text(value, style='dim', grow=False):
    w = Gtk.Label(label=value, xalign=0, hexpand=grow, css_classes=[style])
    if grow:
        w.set_ellipsize(Pango.EllipsizeMode.END)
        w.set_tooltip_text(value)
    return w


def btn(name, fn, style='action'):
    w = Gtk.Button(label=name, css_classes=style.split(), valign=Gtk.Align.CENTER)
    w.connect('clicked', lambda _: fn())
    return w


def clear(w):
    while child := w.get_first_child():
        w.remove(child)


def image(url):
    qr = QRCode()
    qr.add_data(url)
    m = qr.get_matrix()
    scale = max(2, 250 // len(m))
    size = len(m) * scale
    data = b''.join(b''.join((b'\0' if v else b'\xff') * (3 * scale) for v in row) * scale for row in m)
    texture = Gdk.MemoryTexture.new(size, size, Gdk.MemoryFormat.R8G8B8, GLib.Bytes.new(data), 3 * size)
    return Gtk.Picture.new_for_paintable(texture)


class Window(Gtk.ApplicationWindow):
    def __init__(self, app, demo):
        super().__init__(application=app, title='小米云盘 · Linux 非官方客户端', default_width=1040, default_height=690)
        self.version = 0
        self.busy = False
        self.manager = None
        self.debug_window = None
        self.debug_timer = 0
        self._debug_lines = None
        self.cancel = threading.Event()
        self.connect('close-request', self.stop)
        if demo:
            self.enter(DemoClient())
        else:
            self.login()

    def stop(self, *_):
        if self.manager and (self.busy or self.manager.counts()['active']):
            self.status.set_text('请先完成操作或取消传输任务')
            return True
        log.debug("停止当前会话 debug=%s", debug_enabled())
        if self.debug_window is not None:
            self.debug_window.close()
        self.version += 1
        self.cancel.set()
        if self.manager:
            self.manager.shutdown()
            self.manager = self.client = None
        return False

    def work(self, job, done, fail):
        version = self.version

        def dispatch(callback, result):
            if version == self.version:
                callback(result)
            return False

        def worker():
            try:
                result = job()
            except Exception as e:
                if isinstance(e, MiDriveError):
                    msg = e.message
                    log.warning("后台操作失败：%s", msg)
                else:
                    log.exception("后台操作发生未预期异常")
                    if debug_enabled():
                        msg = f'调试错误（{type(e).__name__}）：{e}'
                    else:
                        msg = '操作失败，请检查网络或文件权限'
                GLib.idle_add(dispatch, fail, msg)
            else:
                GLib.idle_add(dispatch, done, result)
        threading.Thread(target=worker, daemon=True).start()

    def login(self):
        if self.stop():
            return
        log.info("显示登录界面")
        self.hint = text('扫码登录仅在本次运行中有效')
        self.hint.set_wrap(True)
        self.hint.set_max_width_chars(28)
        self.code = box(vertical=True)
        self.scan = btn('获取小米账号登录二维码', self.start_scan, 'action primary')
        links = [btn('离线体验', lambda: self.enter(DemoClient()))]
        if debug_enabled():
            links.append(btn('查看调试日志', self.show_debug))
        links.append(Gtk.LinkButton(uri='https://i.mi.com/', label='打开小米云服务官网'))
        panel = box(Gtk.Image(icon_name='folder-remote-symbolic', pixel_size=52, css_classes=['folder']),
                    text('小米云盘', 'title'), text('Linux  ·  非官方客户端'), self.code, self.hint, self.scan,
                    *links, vertical=True, style='card')
        panel.set_size_request(350, -1)
        panel.set_halign(Gtk.Align.CENTER)
        panel.set_valign(Gtk.Align.CENTER)
        self.set_child(panel)

    def start_scan(self):
        self.stop()
        self.cancel = cancel = threading.Event()
        auth = TemporaryAuth()
        clear(self.code)
        self.hint.set_text('正在获取二维码…')
        self.scan.set_sensitive(False)

        def error(msg):
            clear(self.code)
            self.hint.set_text(msg)
            self.scan.set_sensitive(True)

        def show(qr):
            self.code.append(image(qr.login_url))
            self.hint.set_text('用手机小米账号扫码，核对信息后确认')
            self.scan.set_sensitive(True)
            self.scan.set_label('刷新二维码')
            self.work(lambda: auth.poll_qr(qr, cancel), lambda data: self.enter(MiDriveClient(auth, data)), error)
        self.work(auth.start_qr, show, error)

    def enter(self, client):
        self.stop()
        demo = isinstance(client, DemoClient)
        log.info("进入%s会话", "离线演示" if demo else "云盘")
        self.client = client
        self.manager = TransferManager(client, on_change=lambda: GLib.idle_add(self.progress, client))
        self.clip = None
        self.path = [('0', '全部文件')]
        self.nav = [btn(title, lambda i=i: self.go(i)) for i, title in enumerate(['全部文件','传输列表','最近删除'])]
        self.quota = text('读取容量中…')
        self.bar = Gtk.ProgressBar()
        side_children = [text('小米云盘', 'title'), text('离线演示 · 退出重置' if demo else 'Linux · 非官方'),
                         Gtk.Separator(), *self.nav, Gtk.Box(vexpand=True), text('云空间'), self.bar, self.quota]
        if debug_enabled():
            side_children.append(btn('查看调试日志', self.show_debug))
        side_children.append(btn('退出演示' if demo else '退出登录', self.login))
        side = box(*side_children, vertical=True, style='side')
        side.set_size_request(184, -1)
        self.search = Gtk.SearchEntry(placeholder_text='搜索全部文件，按回车')
        self.search.connect('activate', lambda w: self.go(0, query=w.get_text().strip()))
        self.search.connect('stop-search', lambda _: self.go(0))
        self.heading = text('', 'title', True)
        self.tools = box()
        self.actions = box()
        self.rows = Gtk.ListBox(activate_on_single_click=False)
        self.rows.connect('selected-rows-changed', self.selection)
        self.rows.connect('row-activated', self.open_row)
        self.rows.set_placeholder(text('暂无项目'))
        self.status = text('', 'dim', True)
        self.more = btn('加载更多', self.load)
        main = box(box(self.heading, self.search, btn('刷新', self.reload)), self.tools, self.actions,
                   Gtk.ScrolledWindow(child=self.rows, vexpand=True, hexpand=True), box(self.status, self.more),
                   vertical=True, style='page')
        self.set_child(box(side, main))
        self.go(0)

    def go(self, page, path=None, query=''):
        self.page, self.query = page, query
        self.search.set_text(query)
        self.path = path or self.path[:1]
        for i, w in enumerate(self.nav):
            w.set_css_classes(['action', 'active'] if i == page else ['action'])
        self.reload()

    def reload(self):
        self.version += 1
        self.num, self.cursor = 1, ''
        clear(self.rows)
        clear(self.tools)
        self.actions.hide()
        self.more.hide()
        self.rows.set_selection_mode(Gtk.SelectionMode.NONE if self.page == 1 else Gtk.SelectionMode.MULTIPLE)
        title = self.nav[self.page].get_label() if self.page else ' / '.join(x[1] for x in self.path)
        self.heading.set_text('搜索：' + self.query if self.query else title)
        self.heading.set_tooltip_text(self.heading.get_text())
        self.work(self.client.quota, self.capacity, lambda _: self.quota.set_text('容量暂不可用'))
        if self.page == 1:
            self.tools.append(btn('清除已结束任务', self.manager.clear_finished))
            self.progress(self.client)
            return
        if not self.page and not self.query:
            if len(self.path) > 1:
                self.tools.append(btn('上一级', lambda: self.go(0, self.path[:-1])))
            self.tools.append(btn('上传文件', lambda: self.choose([]), 'action primary'))
            self.tools.append(btn('新建文件夹', self.name_dialog))
            if self.clip:
                self.tools.append(btn('粘贴到此处', self.paste))
                self.tools.append(btn('取消', self.unclip))
        self.tools.append(Gtk.Box(hexpand=True))
        self.tools.append(btn('全选', self.rows.select_all))
        self.tools.append(btn('取消选择', self.rows.unselect_all))
        self.load()

    def capacity(self, q):
        self.bar.set_fraction(q.percent / 100)
        self.quota.set_text(f'{format_size(q.used)} / {format_size(q.total)}')

    def load(self):
        self.more.hide()
        self.status.set_text('加载中…')
        client, query, num = self.client, self.query, self.num
        page, cursor, parent = self.page, self.cursor, self.path[-1][0]

        def job():
            if page == 2:
                return client.list_trash(cursor)
            return client.search(query, num) if query else client.list_children(parent, num)

        def show(result):
            for item in result.items:
                icon = Gtk.Image(icon_name='folder-symbolic' if item.is_folder else 'text-x-generic-symbolic',
                                 pixel_size=25, css_classes=['folder' if item.is_folder else 'file'])
                size = text('文件夹' if item.is_folder else format_size(item.size))
                size.set_width_chars(12)
                row = Gtk.ListBoxRow(child=box(icon, text(item.name, 'name', True), size, text(format_time(item.modify_time))))
                row.item = item
                self.rows.append(row)
            self.num += 1
            self.cursor = result.cursor
            self.more.set_visible(result.has_more)
            self.status.set_text('进入目标文件夹后粘贴' if self.clip else '单击选择，Ctrl 或 Shift 多选，双击进入文件夹' if not page else '选择项目进行恢复或彻底删除')
        self.work(job, show, self.status.set_text)

    def open_row(self, _, row):
        if self.page == 0 and row.item.is_folder:
            self.go(0, self.path + [(row.item.id, row.item.name)])

    def selection(self, rows):
        selected = [r.item for r in rows.get_selected_rows()]
        clear(self.actions)
        self.actions.set_visible(bool(selected))
        if not selected:
            return
        self.actions.append(text(f'已选 {len(selected)} 项'))
        if self.page == 2:
            self.actions.append(btn('恢复', lambda: self.batch('restore', selected)))
        else:
            self.actions.append(btn('下载', lambda: self.choose(selected)))
            if len(selected) == 1:
                self.actions.append(btn('重命名', lambda: self.name_dialog(selected[0])))
            for op, title in [('move','移动'), ('copy','复制')]:
                self.actions.append(btn(title, lambda k=op: self.clipboard(k, selected)))
        permanent = self.page == 2
        msg = f'彻底删除 {len(selected)} 项？无法撤销。' if permanent else f'将 {len(selected)} 项移至最近删除？'
        self.actions.append(btn('彻底删除' if permanent else '删除', lambda: self.dialog('确认删除', text(msg),
                            lambda: self.batch('purge' if permanent else 'trash', selected))))

    def clipboard(self, op, items):
        self.clip = op, items
        self.go(0)

    def unclip(self):
        self.clip = None
        self.reload()

    def paste(self):
        op, items = self.clip
        self.clip = None
        self.batch(op, items, self.path[-1][0])

    def batch(self, op, items, *args):
        method = getattr(self.client, op)
        self.busy = True
        self.set_sensitive(False)
        self.status.set_text('正在处理…')
        completed = []
        log.info("批量操作开始 op=%s count=%d", op, len(items))

        def job():
            for item in items:
                method(item.id if hasattr(item, 'id') else item, *args)
                completed.append(item)

        def finish(error):
            self.busy = False
            self.set_sensitive(True)
            self.reload()
            if error:
                log.warning("批量操作部分完成 op=%s completed=%d/%d error=%s", op, len(completed), len(items), error)
                self.dialog(f'完成 {len(completed)}/{len(items)} 项', text(error), lambda: None)
            else:
                log.info("批量操作完成 op=%s count=%d", op, len(completed))
        self.work(job, finish, finish)

    def dialog(self, title, body, fn):
        w = Gtk.Window(title=title, modal=True, transient_for=self, destroy_with_parent=True, default_width=380)

        def accept():
            if fn() is not False:
                w.destroy()
        w.set_child(box(body, box(Gtk.Box(hexpand=True), btn('取消', w.destroy), btn('确定', accept, 'action primary')),
                        vertical=True, style='card'))
        w.present()

    def name_dialog(self, item=None):
        entry = Gtk.Entry(text=item.name if item else '', placeholder_text='输入名称')
        warning = text('')
        parent = self.path[-1][0]

        def save():
            name = entry.get_text()
            if not validate_name(name):
                warning.set_text('名称为空、过长或包含非法字符')
                return False
            if item:
                self.batch('rename', [item], name)
            else:
                self.batch('create_folder', [name], parent)
        self.dialog('重命名' if item else '新建文件夹', box(entry, warning, vertical=True), save)

    def choose(self, items):
        action = Gtk.FileChooserAction.SELECT_FOLDER if items else Gtk.FileChooserAction.OPEN
        self.picker = Gtk.FileChooserNative.new('选择下载目录' if items else '选择上传文件', self, action, '确定', '取消')
        self.picker.set_select_multiple(not items)
        parent = self.path[-1][0]

        def response(dialog, code):
            if code == Gtk.ResponseType.ACCEPT:
                paths = [file.get_path() for file in dialog.get_files()]
                if not paths or not all(paths):
                    self.status.set_text('请选择本地路径')
                else:
                    log.info("已选择%s数量=%d", "下载目录" if items else "上传文件", len(paths) if not items else 1)
                    for item in items:
                        self.manager.enqueue_download(item, paths[0])
                    if not items:
                        for path in paths:
                            self.manager.enqueue_upload(path, parent)
                    self.go(1)
            dialog.destroy()
        self.picker.connect('response', response)
        self.picker.show()

    def progress(self, client):
        if self.client is not client or self.page != 1:
            return False
        clear(self.rows)
        self.status.set_text(f"{self.manager.counts()['active']} 个任务进行中")
        for t in self.manager.tasks():
            detail = t.display_detail + ('  ' + t.result_path if t.state == DONE else '')
            row = box(box(text(('上传  ' if t.kind == 'upload' else '下载  ') + t.name, 'name', True),
                          Gtk.ProgressBar(fraction=t.progress), text(detail, 'dim', True), vertical=True))
            if t.active:
                row.append(btn('取消', lambda tid=t.id: self.manager.cancel(tid)))
            elif t.state != DONE:
                row.append(btn('重试', lambda tid=t.id: self.manager.retry(tid)))
            self.rows.append(row)
        return False

    def show_debug(self):
        if self.debug_window is not None:
            self.debug_window.present()
            return
        log.debug("打开界面调试日志窗口")
        path = debug_log_path()
        header = text('日志文件：' + (str(path) if path else '不可用（仅终端和内存）'), 'dim', True)
        header.set_selectable(True)
        hint = text('实时刷新；选中文本后可按 Ctrl+C 复制。', 'dim', True)
        self.debug_view = Gtk.TextView(editable=False, cursor_visible=False,
                                       wrap_mode=Gtk.WrapMode.WORD_CHAR, css_classes=['debug-log'])
        scroller = Gtk.ScrolledWindow(vexpand=True, hexpand=True)
        scroller.set_child(self.debug_view)
        controls = box(Gtk.Box(hexpand=True), btn('清空显示', self.clear_debug_logs),
                       btn('关闭', self.close_debug_window))
        window = Gtk.Window(title='调试日志', transient_for=self, modal=False, destroy_with_parent=True,
                            default_width=860, default_height=540)
        window.set_child(box(header, hint, scroller, controls, vertical=True, style='page'))
        window.connect('close-request', self.debug_closed)
        self.debug_window = window
        self._debug_lines = None
        window.present()
        self.refresh_debug()
        self.debug_timer = GLib.timeout_add(350, self.refresh_debug)

    def refresh_debug(self):
        if self.debug_window is None:
            return False
        lines = recent_logs()
        if lines != self._debug_lines:
            self._debug_lines = lines
            buffer = self.debug_view.get_buffer()
            buffer.set_text('\n'.join(lines) if lines else '（暂无调试日志）')
            buffer.place_cursor(buffer.get_end_iter())
            self.debug_view.scroll_mark_onscreen(buffer.get_insert())
        return True

    def clear_debug_logs(self):
        clear_logs()
        self._debug_lines = None
        self.refresh_debug()

    def close_debug_window(self):
        if self.debug_window is not None:
            self.debug_window.close()

    def debug_closed(self, *_):
        if self.debug_timer:
            GLib.source_remove(self.debug_timer)
            self.debug_timer = 0
        self.debug_window = None
        self.debug_view = None
        return False


def run(demo=False, debug=False, log_file=None):
    log_path = setup_debug(debug, log_file)
    log.info("启动小米云盘 Linux %s demo=%s debug=%s log=%s", __version__, demo, debug, log_path or "未写入文件")

    def activate(app):
        log.debug("激活应用窗口")
        css = Gtk.CssProvider()
        css.load_from_path(str(Path(__file__).with_name('assets') / 'desktop.css'))
        Gtk.StyleContext.add_provider_for_display(Gdk.Display.get_default(), css, 600)
        Window(app, demo).present()
    app = Gtk.Application(application_id=APP_ID, flags=Gio.ApplicationFlags.NON_UNIQUE)
    app.connect('activate', activate)
    try:
        return app.run([])
    finally:
        log.debug("应用退出")
        setup_debug(False)
