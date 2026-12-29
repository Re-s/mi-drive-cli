"""命令行界面。

CLI 直接复用 :mod:`mi_drive.client` 与 :mod:`mi_drive.auth`，不依赖 GTK。
所有命令默认输出便于阅读的文本；全局 ``--json`` 输出机器可读的 JSON。
"""
from __future__ import annotations

import argparse
import json
import os
import sys
import time
import unicodedata
from pathlib import Path
from typing import Callable, Iterable, TextIO

from . import __version__
from .auth import AuthService
from .client import MiDriveClient
from .errors import MiDriveError, QRExpired
from .mock import DemoClient
from .models import Item, Page, Quota, TrashItem
from .names import (
    format_full_time,
    format_size,
    local_safe_name,
    type_label,
    validate_name,
)
from .vendor.qrcode import QRCode


class CliError(Exception):
    """命令行用法或本地操作错误。"""


def _env_flag(name: str) -> bool:
    return os.environ.get(name, "").strip().lower() in {"1", "true", "yes", "on", "debug"}


# ---------------------------------------------------------------------- 参数解析
def _add_global_options(parser: argparse.ArgumentParser, *, root: bool = False) -> None:
    """全局选项既可放在子命令前，也可放在子命令后。"""
    def defaults(value):
        return {"default": value} if root else {"default": argparse.SUPPRESS}

    parser.add_argument(
        "--json",
        action="store_true",
        help="以 JSON 输出结果（便于脚本处理）",
        **defaults(False),
    )
    parser.add_argument(
        "--demo",
        action="store_true",
        help="使用离线演示数据，不读取或修改账号凭据",
        **defaults(False),
    )
    parser.add_argument(
        "-d",
        "--debug",
        action="store_true",
        help="启用运行时调试日志",
        **defaults(False),
    )
    parser.add_argument(
        "--log-file",
        metavar="路径",
        help="调试日志文件路径（隐含 --debug）",
        **defaults(None),
    )
    parser.add_argument(
        "--config-dir",
        metavar="目录",
        help="配置目录（默认 ~/.config/mi-drive-linux）",
        **defaults(None),
    )


def _add_common_leaf(parser: argparse.ArgumentParser, command: str) -> argparse.ArgumentParser:
    _add_global_options(parser)
    parser.set_defaults(command=command)
    return parser


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="mi-drive",
        description="小米云盘 Linux 客户端（非官方）。\n不指定子命令时启动 GTK 图形界面；命令行用法见下方子命令。",
        formatter_class=argparse.RawDescriptionHelpFormatter,
    )
    _add_global_options(parser, root=True)
    parser.add_argument("--version", action="version", version=f"%(prog)s {__version__}")
    sub = parser.add_subparsers(dest="command", metavar="命令")

    _add_common_leaf(sub.add_parser("login", help="在终端扫码登录并保存凭据"), "login")

    _add_common_leaf(sub.add_parser("logout", help="删除本机保存的登录凭据"), "logout")
    _add_common_leaf(sub.add_parser("status", help="检查登录状态并验证会话"), "status")
    _add_common_leaf(sub.add_parser("quota", help="查看云空间容量"), "quota")

    p = _add_common_leaf(sub.add_parser("ls", help="列出目录内容"), "ls")
    p.add_argument("remote", nargs="?", default="/", metavar="远程路径", help="远程目录（默认 /）")
    p.add_argument("--page", type=int, default=1, metavar="N", help="页码（默认 1）")
    p.add_argument("--limit", type=int, default=100, metavar="N", help="每页数量（默认 100）")
    p.add_argument("--all", action="store_true", help="自动翻页获取全部项目")

    p = _add_common_leaf(sub.add_parser("search", help="搜索云盘中的文件和文件夹"), "search")
    p.add_argument("query", metavar="关键词")
    p.add_argument("--page", type=int, default=1, metavar="N", help="页码（默认 1）")
    p.add_argument("--limit", type=int, default=100, metavar="N", help="每页数量（默认 100）")

    p = _add_common_leaf(sub.add_parser("info", help="查看远程项目详情"), "info")
    p.add_argument("target", metavar="远程路径或 id:ID")

    p = _add_common_leaf(sub.add_parser("mkdir", help="新建文件夹"), "mkdir")
    p.add_argument("-p", "--parents", action="store_true", help="自动创建缺失的上级目录")
    p.add_argument("remote", metavar="远程路径")

    p = _add_common_leaf(sub.add_parser("upload", help="上传本地文件或文件夹"), "upload")
    p.add_argument("local", nargs="+", metavar="本地路径")
    p.add_argument("--to", default="/", metavar="远程目录", help="远端目标目录（默认 /）")
    p.add_argument("--name", metavar="名称", help="上传后的文件名（仅单个文件时可用）")
    p.add_argument("-r", "--recursive", action="store_true", help="递归上传文件夹")

    p = _add_common_leaf(sub.add_parser("download", help="下载远程文件或文件夹"), "download")
    p.add_argument("remote", nargs="+", metavar="远程路径或 id:ID")
    p.add_argument("-O", "--dest-dir", default=".", metavar="目录", help="本地目标目录（默认当前目录）")
    p.add_argument("-o", "--output", metavar="路径", help="指定本地输出路径（仅单个远程项目时可用）")
    p.add_argument("--overwrite", action="store_true", help="覆盖已存在的本地文件或合并目录")

    p = _add_common_leaf(sub.add_parser("rename", help="重命名远程项目"), "rename")
    p.add_argument("target", metavar="远程路径或 id:ID")
    p.add_argument("new_name", metavar="新名称")

    p = _add_common_leaf(sub.add_parser("mv", help="移动远程项目到目标目录"), "mv")
    p.add_argument("target", nargs="+", metavar="远程路径或 id:ID")
    p.add_argument("dest", metavar="目标目录")

    p = _add_common_leaf(sub.add_parser("cp", help="复制远程项目到目标目录"), "cp")
    p.add_argument("target", nargs="+", metavar="远程路径或 id:ID")
    p.add_argument("dest", metavar="目标目录")

    p = _add_common_leaf(sub.add_parser("rm", help="将远程项目移至最近删除"), "rm")
    p.add_argument("target", nargs="+", metavar="远程路径或 id:ID")

    p = _add_common_leaf(sub.add_parser("trash", help="管理最近删除（不指定子命令时列出）"), "trash")
    trash_sub = p.add_subparsers(dest="trash_command", metavar="操作")
    t = _add_common_leaf(trash_sub.add_parser("list", help="列出最近删除"), "trash")
    t.add_argument("--all", action="store_true", help="自动翻页列出全部项目")
    t = _add_common_leaf(trash_sub.add_parser("restore", help="从最近删除恢复项目"), "trash")
    t.add_argument("id", nargs="+", metavar="ID")
    t = _add_common_leaf(trash_sub.add_parser("purge", help="彻底删除最近删除中的项目"), "trash")
    t.add_argument("id", nargs="+", metavar="ID")
    t.add_argument("--yes", action="store_true", help="确认永久删除（不可恢复）")

    _add_common_leaf(sub.add_parser("gui", help="启动 GTK 图形界面"), "gui")
    return parser


# ---------------------------------------------------------------------- 输出与格式
def _display_width(value: str) -> int:
    width = 0
    for ch in value:
        if unicodedata.combining(ch):
            continue
        width += 2 if unicodedata.east_asian_width(ch) in ("W", "F") else 1
    return width


def _pad(value: str, width: int, *, right: bool = False) -> str:
    gap = max(0, width - _display_width(value))
    return (" " * gap + value) if right else (value + " " * gap)


def _table(headers: list[str], rows: Iterable[Iterable[str]], aligns: list[str] | None = None) -> str:
    data = [[str(cell) for cell in row] for row in rows]
    columns = len(headers)
    aligns = aligns or ["left"] * columns
    widths = [max([_display_width(headers[i])] + [_display_width(r[i]) for r in data]) for i in range(columns)]
    lines = ["  ".join(_pad(headers[i], widths[i], right=(aligns[i] == "right")) for i in range(columns))]
    lines.append("  ".join("-" * widths[i] for i in range(columns)))
    for row in data:
        lines.append(
            "  ".join(_pad(row[i], widths[i], right=(aligns[i] == "right")) for i in range(columns))
        )
    return "\n".join(lines)


def _print(out: TextIO, text: str = "") -> None:
    out.write(text + "\n")


def _dump_json(out: TextIO, payload) -> None:
    json.dump(payload, out, ensure_ascii=False, indent=2)
    out.write("\n")


def _item_dict(item: Item | TrashItem) -> dict:
    payload = {
        "id": item.id,
        "name": item.name,
        "type": item.type,
        "is_folder": item.is_folder,
        "size": item.size,
        "modify_time": item.modify_time,
    }
    if isinstance(item, Item):
        payload.update(
            {
                "parent_id": item.parent_id,
                "sha1": item.sha1,
                "label": item.label,
                "create_time": item.create_time,
            }
        )
    else:
        payload["label"] = item.label
    return payload


def _quota_dict(quota: Quota) -> dict:
    return {
        "total": quota.total,
        "used": quota.used,
        "available": quota.available,
        "percent": round(quota.percent, 2),
        "drive_used": quota.drive_used,
        "gallery_used": quota.gallery_used,
    }


def _list_table(items: Iterable[Item | TrashItem]) -> str:
    rows = []
    for item in items:
        size = "—" if item.is_folder else format_size(item.size)
        rows.append(
            [
                item.id,
                "文件夹" if item.is_folder else type_label(item.type, item.name),
                size,
                format_full_time(item.modify_time),
                item.name,
            ]
        )
    return _table(
        ["ID", "类型", "大小", "修改时间", "名称"],
        rows,
        ["left", "left", "right", "left", "left"],
    )


def _remote_display(base: str, name: str) -> str:
    base = base.rstrip("/")
    return f"/{name}" if not base else f"{base}/{name}"


class _Progress:
    """终端上的单行进度显示；非 TTY 或 JSON 模式下自动静默。"""

    def __init__(self, stream: TextIO, enabled: bool, label: str, *, phase: str = ""):
        self.stream = stream
        self.enabled = enabled
        self.label = label
        self.phase = phase
        self.started = False
        self.last = 0.0
        self.last_len = 0

    def update(self, done: int, total: int, phase: str | None = None) -> None:
        if not self.enabled:
            return
        now = time.monotonic()
        if now - self.last < 0.08 and total > 0 and done < total:
            return
        self.last = now
        self.started = True
        if phase:
            self.phase = phase
        ratio = (done / total) if total > 0 else 0.0
        ratio = max(0.0, min(1.0, ratio))
        width = 24
        filled = int(ratio * width)
        bar = "#" * filled + "-" * (width - filled)
        phase = {"hash": "校验", "upload": "上传"}.get(self.phase, self.phase or "处理")
        label = self.label if _display_width(self.label) <= 24 else self.label[:12] + "…" + self.label[-10:]
        line = f"{phase} {label} [{bar}] {ratio * 100:5.1f}% {format_size(done)} / {format_size(total)}"
        padding = " " * max(0, self.last_len - _display_width(line))
        self.stream.write("\r" + line + padding)
        self.stream.flush()
        self.last_len = _display_width(line)

    def finish(self) -> None:
        if self.enabled and self.started:
            self.stream.write("\n")
            self.stream.flush()
            self.started = False


# ---------------------------------------------------------------------- 二维码
def render_qr_lines(data: str, *, color: bool = True) -> list[str]:
    """把二维码渲染为终端行；``color=True`` 使用 ANSI 上下半块，兼容深色背景。"""
    qr = QRCode(border=4, box_size=1)
    qr.add_data(data)
    matrix = qr.get_matrix()
    width = len(matrix[0])
    lines: list[str] = []
    if color:
        for row_index in range(0, len(matrix), 2):
            upper = matrix[row_index]
            lower = matrix[row_index + 1] if row_index + 1 < len(matrix) else [False] * width
            cells = []
            for top, bottom in zip(upper, lower):
                fg = 30 if top else 97       # 黑色模块 / 白色背景
                bg = 40 if bottom else 107
                cells.append(f"\x1b[{fg};{bg}m▀")
            cells.append("\x1b[0m")
            lines.append("".join(cells))
    else:
        for row in matrix:
            lines.append("".join("██" if cell else "  " for cell in row))
    return lines


def _show_qr(data: str, stream: TextIO) -> None:
    color = bool(getattr(stream, "isatty", lambda: False)())
    for line in render_qr_lines(data, color=color):
        stream.write(line + "\n")
    stream.flush()


# ---------------------------------------------------------------------- 客户端与路径
def _service(args) -> AuthService:
    return AuthService(args.config_dir) if args.config_dir else AuthService()


def _client_for(args):
    if args.demo:
        return DemoClient()
    service = _service(args)
    auth = service.load()
    if not auth:
        raise CliError("尚未登录，请先运行：mi-drive login")
    return MiDriveClient(service, auth)


def _iter_children(client, parent_id: str) -> Iterable[Item]:
    page = 1
    while True:
        result = client.list_children(parent_id, page, 500)
        yield from result.items
        if not result.has_more or not result.items:
            break
        page += 1


def _find_child(client, parent_id: str, name: str) -> Item | None:
    folded = None
    want = name.casefold()
    for item in _iter_children(client, parent_id):
        if item.name == name:
            return item
        if folded is None and item.name.casefold() == want:
            folded = item
    return folded


def _remote_parts(spec: str) -> list[str]:
    if not isinstance(spec, str) or not spec.strip() or spec.strip() == "/":
        return []
    parts: list[str] = []
    for segment in spec.split("/"):
        if segment in ("", "."):
            continue
        if segment == "..":
            raise CliError("远程路径不支持 ..")
        parts.append(segment)
    return parts


def _resolve_item(client, spec: str) -> Item:
    if spec is None:
        raise CliError("缺少远程路径")
    text = spec.strip()
    if not text:
        raise CliError("缺少远程路径")
    if text in ("/", "0"):
        return Item(id="0", parent_id="0", name="/", type="folder")
    if text.startswith("id:"):
        item_id = text[3:].strip()
        if not item_id:
            raise CliError("id: 后缺少项目 ID")
        if item_id == "0":
            return Item(id="0", parent_id="0", name="/", type="folder")
        return client.get_info(item_id)
    parts = _remote_parts(text)
    current = Item(id="0", parent_id="0", name="/", type="folder")
    consumed: list[str] = []
    for segment in parts:
        if not current.is_folder:
            raise CliError(f"路径中的项目不是文件夹：{'/' + '/'.join(consumed)}")
        child = _find_child(client, current.id, segment)
        consumed.append(segment)
        if child is None:
            raise CliError(f"找不到远程路径：/{'/'.join(consumed)}")
        current = child
    return current


def _resolve_folder(client, spec: str) -> Item:
    item = _resolve_item(client, spec)
    if not item.is_folder:
        raise CliError(f"不是文件夹：{spec}")
    return item


# ---------------------------------------------------------------------- 命令实现
def _cmd_login(args, out: TextIO, err: TextIO) -> int:
    if args.demo:
        raise CliError("演示模式无需登录")
    service = _service(args)
    while True:
        qr = service.start_qr()
        _show_qr(qr.login_url, err)
        _print(err, f"请用小米账号 App 扫描二维码并确认（约 {qr.remaining()} 秒内有效，Ctrl+C 取消）")
        try:
            auth = service.poll_qr(qr)
        except QRExpired:
            _print(err, "二维码已过期，正在重新获取…")
            continue
        except KeyboardInterrupt:
            _print(err, "\n已取消登录")
            return 130
        break
    payload = {
        "user_id": auth["userId"],
        "config": str(service.auth_path),
        "auto_refresh": bool(auth.get("passToken")),
    }
    if args.json:
        _dump_json(out, payload)
    else:
        _print(out, f"登录成功：用户 ID {auth['userId']}")
        _print(out, f"凭据已保存到 {service.auth_path}（仅当前用户可读）")
    return 0


def _cmd_logout(args, out: TextIO, err: TextIO) -> int:
    service = _service(args)
    removed = service.has_saved_session()
    service.clear()
    payload = {"logged_out": True, "removed": removed, "config": str(service.auth_path)}
    if args.json:
        _dump_json(out, payload)
    else:
        _print(out, "已退出登录" if removed else "当前未登录")
    return 0


def _cmd_status(args, out: TextIO, err: TextIO) -> int:
    if args.demo:
        payload = {"mode": "demo", "logged_in": True, "account_required": False}
        if args.json:
            _dump_json(out, payload)
        else:
            _print(out, "模式：离线演示（不读取或写入账号凭据）")
        return 0
    service = _service(args)
    auth = service.load()
    if not auth:
        payload = {"logged_in": False, "config": str(service.auth_path)}
        if args.json:
            _dump_json(out, payload)
        else:
            _print(out, f"未登录（凭据文件：{service.auth_path}）")
        return 1
    client = MiDriveClient(service, auth)
    quota = client.quota()
    payload = {
        "logged_in": True,
        "user_id": auth["userId"],
        "config": str(service.auth_path),
        "auto_refresh": bool(auth.get("passToken")),
        "quota": _quota_dict(quota),
    }
    if args.json:
        _dump_json(out, payload)
    else:
        _print(out, f"登录状态：已登录（用户 ID {auth['userId']}）")
        _print(out, f"凭据文件：{service.auth_path}")
        _print(out, "自动续期：" + ("可用" if auth.get("passToken") else "不可用（无长期凭据）"))
        _print(out, f"空间：{format_size(quota.used)} / {format_size(quota.total)}（{quota.percent:.1f}%）")
    return 0


def _cmd_quota(args, out: TextIO, err: TextIO) -> int:
    quota = _client_for(args).quota()
    if args.json:
        _dump_json(out, _quota_dict(quota))
    else:
        _print(out, f"总空间：{format_size(quota.total)}")
        _print(out, f"已使用：{format_size(quota.used)}（{quota.percent:.1f}%）")
        _print(out, f"可用：  {format_size(quota.available)}")
        _print(out, f"云盘：  {format_size(quota.drive_used)}")
        _print(out, f"相册：  {format_size(quota.gallery_used)}")
    return 0


def _cmd_ls(args, out: TextIO, err: TextIO) -> int:
    client = _client_for(args)
    target = _resolve_folder(client, args.remote)
    display_path = args.remote if args.remote.startswith("/") else _remote_display("/", args.remote)
    if args.all:
        items: list[Item] = []
        page = 1
        total = 0
        while True:
            result = client.list_children(target.id, page, 500)
            items.extend(result.items)
            total = result.total
            if not result.has_more or not result.items:
                break
            page += 1
        has_more = False
    else:
        page_no = max(1, int(args.page))
        limit = max(1, min(int(args.limit), 500))
        result = client.list_children(target.id, page_no, limit)
        items = result.items
        total = result.total
        has_more = result.has_more
    if args.json:
        _dump_json(
            out,
            {
                "path": display_path,
                "id": target.id,
                "items": [_item_dict(item) for item in items],
                "count": len(items),
                "total": total,
                "has_more": has_more,
            },
        )
    else:
        if items:
            _print(out, _list_table(items))
        else:
            _print(out, "（空目录）")
        if has_more:
            _print(err, f"还有更多项目（当前第 {max(1, int(args.page))} 页，{len(items)} 项；使用 --all 或调整 --limit/--page）")
        elif total:
            _print(err, f"共 {total} 项")
    return 0


def _cmd_search(args, out: TextIO, err: TextIO) -> int:
    client = _client_for(args)
    page_no = max(1, int(args.page))
    limit = max(1, min(int(args.limit), 500))
    result = client.search(args.query, page_no, limit)
    if args.json:
        _dump_json(
            out,
            {
                "query": args.query,
                "items": [_item_dict(item) for item in result.items],
                "count": len(result.items),
                "total": result.total,
                "has_more": result.has_more,
                "page": page_no,
            },
        )
    else:
        if result.items:
            _print(out, _list_table(result.items))
        else:
            _print(out, "没有匹配的项目")
        if result.has_more:
            _print(err, f"还有更多结果（当前第 {page_no} 页；使用 --page/--limit 查看更多）")
    return 0


def _cmd_info(args, out: TextIO, err: TextIO) -> int:
    client = _client_for(args)
    item = _resolve_item(client, args.target)
    if args.json:
        _dump_json(out, _item_dict(item))
    else:
        _print(out, f"名称: {item.name}")
        _print(out, f"ID: {item.id}")
        _print(out, f"类型: {'文件夹' if item.is_folder else type_label(item.type, item.name)}")
        _print(out, f"父目录 ID: {item.parent_id}")
        _print(out, f"大小: {'—' if item.is_folder else format_size(item.size)}")
        if item.sha1:
            _print(out, f"SHA-1: {item.sha1}")
        if item.create_time:
            _print(out, f"创建时间: {format_full_time(item.create_time)}")
        _print(out, f"修改时间: {format_full_time(item.modify_time)}")
    return 0


def _cmd_mkdir(args, out: TextIO, err: TextIO) -> int:
    client = _client_for(args)
    parts = _remote_parts(args.remote)
    if not parts:
        raise CliError("不能创建根目录")
    current = Item(id="0", parent_id="0", name="/", type="folder")
    created = False
    for index, name in enumerate(parts):
        if not validate_name(name):
            raise CliError(f"名称无效：{name}")
        child = _find_child(client, current.id, name)
        if child is not None:
            if not child.is_folder:
                raise CliError(f"路径中的项目不是文件夹：/{'/'.join(parts[: index + 1])}")
            current = child
            continue
        if not args.parents and index < len(parts) - 1:
            raise CliError(f"上级目录不存在：/{'/'.join(parts[: index + 1])}（使用 -p 自动创建）")
        current = client.create_folder(name, current.id)
        created = True
    path = "/" + "/".join(parts)
    if args.json:
        payload = _item_dict(current)
        payload.update({"path": path, "created": created})
        _dump_json(out, payload)
    else:
        _print(out, f"{'已创建' if created else '已存在'}文件夹：{path}（ID {current.id}）")
    return 0


def _upload_one(client, source: Path, parent_id: str, name: str | None, args, out: TextIO, err: TextIO, **extra):
    progress = _Progress(err, not args.json and err.isatty(), name or source.name)
    try:
        item = client.upload(
            str(source),
            parent_id,
            name,
            on_progress=lambda done, total, phase: progress.update(done, total, phase),
        )
    finally:
        progress.finish()
    record = {"source": str(source), "item": _item_dict(item)}
    record.update(extra)
    return record


def _upload_tree(client, root: Path, parent_id: str, args, out: TextIO, err: TextIO, base_display: str):
    records: list[dict] = []
    errors: list[dict] = []
    remote_root = client.create_folder(local_safe_name(root.name, "新建文件夹"), parent_id)
    folder_map: dict[Path, str] = {root: remote_root.id}
    for current, dirs, files in os.walk(root, topdown=True, followlinks=False):
        current_path = Path(current)
        dirs[:] = sorted(d for d in dirs if not (current_path / d).is_symlink())
        files.sort()
        remote_parent = folder_map.get(current_path)
        if remote_parent is None:
            errors.append({"source": str(current_path), "error": "上级目录创建失败，已跳过"})
            continue
        rel_parts = current_path.relative_to(root).parts
        remote_dir_display = _remote_display(base_display, "/".join((root.name,) + rel_parts))
        for dirname in dirs:
            child_path = current_path / dirname
            try:
                folder = client.create_folder(local_safe_name(dirname, "新建文件夹"), remote_parent)
                folder_map[child_path] = folder.id
            except MiDriveError as exc:
                errors.append({"source": str(child_path), "error": exc.message})
        for filename in files:
            file_path = current_path / filename
            if file_path.is_symlink() or not file_path.is_file():
                continue
            try:
                record = _upload_one(
                    client,
                    file_path,
                    remote_parent,
                    None,
                    args,
                    out,
                    err,
                    remote=_remote_display(remote_dir_display, file_path.name),
                )
                records.append(record)
                if not args.json:
                    _print(out, f"已上传：{file_path} -> {record['remote']}（ID {record['item']['id']}）")
            except (MiDriveError, OSError) as exc:
                message = exc.message if isinstance(exc, MiDriveError) else (exc.strerror or str(exc))
                errors.append({"source": str(file_path), "error": message})
    return records, errors, remote_root


def _cmd_upload(args, out: TextIO, err: TextIO) -> int:
    client = _client_for(args)
    dest = _resolve_folder(client, args.to)
    if args.name and len(args.local) > 1:
        raise CliError("--name 只能在只上传一个文件时使用")
    uploaded: list[dict] = []
    errors: list[dict] = []
    for raw in args.local:
        source = Path(raw).expanduser()
        if not source.exists():
            errors.append({"source": str(source), "error": "本地路径不存在"})
            continue
        if source.is_symlink():
            errors.append({"source": str(source), "error": "不支持上传符号链接"})
            continue
        if source.is_dir():
            if args.name:
                errors.append({"source": str(source), "error": "--name 不能用于文件夹"})
                continue
            if not args.recursive:
                errors.append({"source": str(source), "error": "目标是文件夹，请使用 -r 递归上传"})
                continue
            try:
                records, tree_errors, remote_root = _upload_tree(
                    client, source, dest.id, args, out, err, args.to
                )
            except (MiDriveError, OSError) as exc:
                message = exc.message if isinstance(exc, MiDriveError) else (exc.strerror or str(exc))
                errors.append({"source": str(source), "error": message})
                continue
            uploaded.extend(records)
            errors.extend(tree_errors)
            if not args.json:
                _print(out, f"文件夹已处理：{source} -> {_remote_display(args.to, remote_root.name)}（{len(records)} 个文件）")
            continue
        if not source.is_file():
            errors.append({"source": str(source), "error": "不是普通文件"})
            continue
        name = args.name if len(args.local) == 1 else None
        try:
            record = _upload_one(client, source, dest.id, name, args, out, err, remote=_remote_display(args.to, name or source.name))
        except (MiDriveError, OSError) as exc:
            message = exc.message if isinstance(exc, MiDriveError) else (exc.strerror or str(exc))
            errors.append({"source": str(source), "error": message})
            continue
        uploaded.append(record)
        if not args.json:
            _print(out, f"已上传：{source} -> {record['remote']}（ID {record['item']['id']}）")
    for item in errors:
        _print(err, f"错误：{item['source']}：{item['error']}")
    if args.json:
        _dump_json(out, {"uploaded": uploaded, "errors": errors})
    elif uploaded:
        total_size = sum(record["item"]["size"] for record in uploaded)
        _print(out, f"完成：上传 {len(uploaded)} 个文件，共 {format_size(total_size)}")
    return 1 if errors else 0


def _check_local_dest(dest: Path, overwrite: bool) -> None:
    if dest.exists() and not overwrite:
        raise CliError(f"本地目标已存在：{dest}（使用 --overwrite 覆盖）")


def _download_one(
    client,
    item: Item,
    dest: Path,
    args,
    out: TextIO,
    err: TextIO,
    results: list[dict],
) -> None:
    _check_local_dest(dest, args.overwrite)
    if dest.exists() and dest.is_dir():
        raise CliError(f"本地目标是文件夹，不能作为文件路径：{dest}")
    progress = _Progress(err, not args.json and err.isatty(), item.name)
    try:
        client.download(
            item.id,
            str(dest),
            on_progress=lambda done, total: progress.update(done, total),
        )
    finally:
        progress.finish()
    results.append(
        {
            "id": item.id,
            "name": item.name,
            "path": str(dest),
            "size": item.size,
        }
    )
    if not args.json:
        _print(out, f"已下载：{item.name} -> {dest}")


def _download_folder(
    client,
    item: Item,
    dest: Path,
    args,
    out: TextIO,
    err: TextIO,
    results: list[dict],
) -> None:
    if dest.exists():
        if not dest.is_dir():
            raise CliError(f"本地目标已存在且不是文件夹：{dest}")
        if not args.overwrite:
            raise CliError(f"本地目标文件夹已存在：{dest}（使用 --overwrite 合并覆盖）")
    else:
        dest.mkdir(parents=True, exist_ok=True)
    children = list(_iter_children(client, item.id))
    for child in children:
        child_dest = dest / local_safe_name(child.name or child.id)
        if child.is_folder:
            _download_folder(client, child, child_dest, args, out, err, results)
        else:
            _download_one(client, child, child_dest, args, out, err, results)


def _cmd_download(args, out: TextIO, err: TextIO) -> int:
    client = _client_for(args)
    if args.output and len(args.remote) != 1:
        raise CliError("-o/--output 只能在只下载一个远程项目时使用")
    out_dir = Path(args.dest_dir).expanduser()
    if args.output:
        output_path = Path(args.output).expanduser()
    else:
        output_path = None
    results: list[dict] = []
    errors: list[dict] = []
    for spec in args.remote:
        try:
            item = _resolve_item(client, spec)
            if item.id == "0":
                raise CliError("不能直接下载根目录，请选择具体文件夹")
            target = output_path if output_path is not None else out_dir / local_safe_name(item.name or item.id)
            before = len(results)
            if item.is_folder:
                _download_folder(client, item, target, args, out, err, results)
            else:
                _download_one(client, item, target, args, out, err, results)
            if item.is_folder and not args.json:
                _print(out, f"文件夹已下载：{item.name} -> {target}（{len(results) - before} 个文件）")
        except (MiDriveError, OSError, CliError) as exc:
            message = exc.message if isinstance(exc, MiDriveError) else (exc.strerror if isinstance(exc, OSError) else str(exc))
            errors.append({"remote": spec, "error": message})
    for entry in errors:
        _print(err, f"错误：{entry['remote']}：{entry['error']}")
    if args.json:
        _dump_json(out, {"downloaded": results, "errors": errors})
    elif results:
        total_size = sum(record["size"] for record in results)
        _print(out, f"完成：下载 {len(results)} 个文件，共 {format_size(total_size)}")
    return 1 if errors else 0


def _cmd_rename(args, out: TextIO, err: TextIO) -> int:
    client = _client_for(args)
    item = _resolve_item(client, args.target)
    if item.id == "0":
        raise CliError("不能重命名根目录")
    if not validate_name(args.new_name):
        raise CliError("名称无效，请检查是否包含特殊字符或长度超限")
    result = client.rename(item.id, args.new_name)
    payload = {"id": item.id, "old_name": item.name, "new_name": args.new_name, "status": "SUCCESS"}
    if args.json:
        _dump_json(out, payload)
    else:
        _print(out, f"已重命名：{item.name} -> {args.new_name}（ID {item.id}）")
    return 0


def _cmd_transfer_many(args, out: TextIO, err: TextIO, operation: str) -> int:
    client = _client_for(args)
    dest = _resolve_folder(client, args.dest)
    method = client.move if operation == "mv" else client.copy
    label = "移动" if operation == "mv" else "复制"
    records: list[dict] = []
    errors: list[dict] = []
    for spec in args.target:
        try:
            item = _resolve_item(client, spec)
            if item.id == "0":
                raise CliError("不能操作根目录")
            method(item.id, dest.id)
            records.append({"id": item.id, "name": item.name, "dest": args.dest})
            if not args.json:
                _print(out, f"已{label}：{item.name}（ID {item.id}） -> {args.dest}")
        except (MiDriveError, CliError) as exc:
            message = exc.message if isinstance(exc, MiDriveError) else str(exc)
            errors.append({"target": spec, "error": message})
    for entry in errors:
        _print(err, f"错误：{entry['target']}：{entry['error']}")
    if args.json:
        _dump_json(out, {"operation": operation, "results": records, "errors": errors})
    return 1 if errors else 0


def _cmd_rm(args, out: TextIO, err: TextIO) -> int:
    client = _client_for(args)
    records: list[dict] = []
    errors: list[dict] = []
    for spec in args.target:
        try:
            item = _resolve_item(client, spec)
            if item.id == "0":
                raise CliError("不能删除根目录")
            client.trash(item.id)
            records.append({"id": item.id, "name": item.name})
            if not args.json:
                _print(out, f"已移至最近删除：{item.name}（ID {item.id}）")
        except (MiDriveError, CliError) as exc:
            message = exc.message if isinstance(exc, MiDriveError) else str(exc)
            errors.append({"target": spec, "error": message})
    for entry in errors:
        _print(err, f"错误：{entry['target']}：{entry['error']}")
    if args.json:
        _dump_json(out, {"trashed": records, "errors": errors})
    return 1 if errors else 0


def _cmd_trash(args, out: TextIO, err: TextIO) -> int:
    client = _client_for(args)
    action = getattr(args, "trash_command", None) or "list"
    if action == "list":
        items: list[TrashItem] = []
        cursor = ""
        has_more = False
        if getattr(args, "all", False):
            while True:
                page = client.list_trash(cursor)
                items.extend(page.items)
                has_more = page.has_more and bool(page.cursor)
                if not has_more:
                    break
                cursor = page.cursor
            cursor = ""
        else:
            page = client.list_trash("")
            items = page.items
            has_more = page.has_more
            cursor = page.cursor
        if args.json:
            _dump_json(
                out,
                {
                    "items": [_item_dict(item) for item in items],
                    "count": len(items),
                    "has_more": has_more,
                    "cursor": cursor,
                },
            )
        else:
            if items:
                _print(out, _list_table(items))
            else:
                _print(out, "（最近删除为空）")
            if has_more:
                _print(err, f"还有更多项目（使用 --all 获取全部，或把 cursor 传给下次查询）：{cursor}")
        return 0

    if action == "restore":
        records: list[dict] = []
        errors: list[dict] = []
        for raw in args.id:
            item_id = raw[3:] if raw.startswith("id:") else raw
            try:
                client.restore(item_id)
                records.append({"id": item_id})
                if not args.json:
                    _print(out, f"已恢复：{item_id}")
            except MiDriveError as exc:
                errors.append({"id": item_id, "error": exc.message})
        for entry in errors:
            _print(err, f"错误：{entry['id']}：{entry['error']}")
        if args.json:
            _dump_json(out, {"restored": records, "errors": errors})
        return 1 if errors else 0

    if action == "purge":
        if not args.yes:
            raise CliError("永久删除不可恢复，请加 --yes 确认")
        records: list[dict] = []
        errors: list[dict] = []
        for raw in args.id:
            item_id = raw[3:] if raw.startswith("id:") else raw
            try:
                client.purge(item_id)
                records.append({"id": item_id})
                if not args.json:
                    _print(out, f"已彻底删除：{item_id}")
            except MiDriveError as exc:
                errors.append({"id": item_id, "error": exc.message})
        for entry in errors:
            _print(err, f"错误：{entry['id']}：{entry['error']}")
        if args.json:
            _dump_json(out, {"purged": records, "errors": errors})
        return 1 if errors else 0
    raise CliError(f"未知的 trash 子命令：{action}")


# ---------------------------------------------------------------------- 入口
_COMMANDS: dict[str, Callable] = {
    "login": _cmd_login,
    "logout": _cmd_logout,
    "status": _cmd_status,
    "quota": _cmd_quota,
    "ls": _cmd_ls,
    "search": _cmd_search,
    "info": _cmd_info,
    "mkdir": _cmd_mkdir,
    "upload": _cmd_upload,
    "download": _cmd_download,
    "rename": _cmd_rename,
    "mv": lambda args, out, err: _cmd_transfer_many(args, out, err, "mv"),
    "cp": lambda args, out, err: _cmd_transfer_many(args, out, err, "cp"),
    "rm": _cmd_rm,
    "trash": _cmd_trash,
}


def run(args, *, client=None, out: TextIO | None = None, err: TextIO | None = None) -> int:
    """执行已解析的命令。测试可注入 ``client`` 与输出流。"""
    out = out if out is not None else sys.stdout
    err = err if err is not None else sys.stderr
    command = getattr(args, "command", None)
    if command in (None, "gui"):
        raise CliError("gui 命令应由 __main__ 启动")
    handler = _COMMANDS.get(command)
    if handler is None:
        raise CliError(f"未知命令：{command}")
    try:
        if client is not None:
            original = _client_for

            def injected(_args):
                return client

            globals()["_client_for"] = injected
            try:
                return handler(args, out, err)
            finally:
                globals()["_client_for"] = original
        return handler(args, out, err)
    except CliError as exc:
        _print(err, f"错误：{exc}")
        return 1
    except MiDriveError as exc:
        suffix = f"（代码 {exc.code}）" if getattr(exc, "code", None) else ""
        _print(err, f"错误：{exc.message}{suffix}")
        return 1
    except BrokenPipeError:
        return 0
    except KeyboardInterrupt:
        _print(err, "\n已取消")
        return 130
    except OSError as exc:
        _print(err, f"错误：{exc.strerror or exc}")
        return 1
