"""小米云盘文件/目录名称规则与格式化工具。

Android 版客户端在本地先校验名称，再提交到服务端。服务端限制：
- 字符数 <= 200 且 UTF-8 字节数 <= 380
- 不能包含 / \\ : * ? < > | " 以及 ASCII 控制字符
- 不能为空、"."、".."、"..."，不能以 ASCII 空格开头或结尾
"""
from __future__ import annotations

import re
from datetime import datetime

MAX_CHARS = 200
MAX_UTF8_BYTES = 380
_FORBIDDEN_EXACT = {".", "..", "..."}
_ILLEGAL_RE = re.compile(r'[/\\:*?<>|"\x00-\x1f\x7f]')


def validate_name(name: str) -> bool:
    if not isinstance(name, str) or not name:
        return False
    if name in _FORBIDDEN_EXACT:
        return False
    if name[0] == " " or name[-1] == " ":
        return False
    if len(name) > MAX_CHARS or len(name.encode("utf-8")) > MAX_UTF8_BYTES:
        return False
    return _ILLEGAL_RE.search(name) is None


def _truncate_codepoints(text: str, max_chars: int, max_bytes: int) -> str:
    if max_chars <= 0 or max_bytes <= 0:
        return ""
    out: list[str] = []
    used_chars = used_bytes = 0
    for ch in text:
        b = len(ch.encode("utf-8"))
        if used_chars + 1 > max_chars or used_bytes + b > max_bytes:
            break
        out.append(ch)
        used_chars += 1
        used_bytes += b
    return "".join(out)


def sanitize_name(raw: str, fallback: str = "未命名") -> str:
    """把本地文件名清理为云端可接受的名称，尽量保留扩展名。"""
    stripped = _ILLEGAL_RE.sub("", raw or "").strip(" ")
    if not stripped or stripped in _FORBIDDEN_EXACT:
        return fallback
    if len(stripped) <= MAX_CHARS and len(stripped.encode("utf-8")) <= MAX_UTF8_BYTES:
        return stripped
    ext = ""
    dot = stripped.rfind(".")
    if 0 < dot < len(stripped) - 1:
        candidate = stripped[dot:]
        if len(candidate) <= 32 and len(candidate.encode("utf-8")) <= 64:
            ext = candidate
    stem = stripped[: -len(ext)] if ext else stripped
    stem = _truncate_codepoints(
        stem, MAX_CHARS - len(ext), MAX_UTF8_BYTES - len(ext.encode("utf-8"))
    ).rstrip(" ")
    result = (stem + ext).strip(" ")
    if not result or result in _FORBIDDEN_EXACT:
        return fallback
    return result


def format_size(num: float | int | None, precision: int = 1) -> str:
    """二进制单位格式化：1.2 GB。"""
    if num is None:
        return "—"
    n = float(num)
    if n < 0:
        return "—"
    units = ["B", "KB", "MB", "GB", "TB", "PB"]
    i = 0
    while n >= 1024 and i < len(units) - 1:
        n /= 1024.0
        i += 1
    if i == 0:
        return f"{int(n)} B"
    if n >= 100:
        return f"{n:.0f} {units[i]}"
    return f"{n:.{precision}f} {units[i]}"


def format_time(ms: float | int | None, with_time: bool = True) -> str:
    if not ms:
        return "—"
    try:
        dt = datetime.fromtimestamp(float(ms) / 1000.0)
    except (ValueError, OSError, OverflowError):
        return "—"
    now = datetime.now()
    if dt.year == now.year:
        return dt.strftime("%m-%d %H:%M" if with_time else "%m-%d")
    return dt.strftime("%Y-%m-%d %H:%M" if with_time else "%Y-%m-%d")


def format_full_time(ms: float | int | None) -> str:
    if not ms:
        return "—"
    try:
        return datetime.fromtimestamp(float(ms) / 1000.0).strftime("%Y-%m-%d %H:%M:%S")
    except (ValueError, OSError, OverflowError):
        return "—"


def format_speed(bytes_per_sec: float) -> str:
    if bytes_per_sec <= 0:
        return ""
    return format_size(bytes_per_sec) + "/s"


def format_eta(seconds: float | None) -> str:
    if seconds is None or seconds < 0 or seconds != seconds or seconds == float("inf"):
        return ""
    seconds = int(seconds)
    if seconds < 60:
        return f"剩余 {max(seconds, 1)} 秒"
    if seconds < 3600:
        return f"剩余 {seconds // 60} 分 {seconds % 60} 秒"
    return f"剩余 {seconds // 3600} 小时 {(seconds % 3600) // 60} 分"


def guess_type(name: str, record_type: str | None = None) -> str:
    """返回 folder / pic / video / audio / doc / other 之一。"""
    if record_type:
        t = record_type.lower()
        if t in ("folder", "pic", "video", "audio", "doc", "other"):
            return t
    ext = name.rsplit(".", 1)[-1].lower() if "." in name else ""
    if ext in {"jpg", "jpeg", "png", "gif", "webp", "bmp", "heic", "heif", "svg", "tiff", "raw", "dng"}:
        return "pic"
    if ext in {"mp4", "mkv", "mov", "avi", "wmv", "flv", "webm", "m4v", "ts", "3gp", "mpg", "mpeg"}:
        return "video"
    if ext in {"mp3", "flac", "wav", "aac", "ogg", "m4a", "wma", "ape", "opus"}:
        return "audio"
    if ext in {
        "pdf", "doc", "docx", "xls", "xlsx", "ppt", "pptx", "txt", "md", "rtf", "csv",
        "odt", "ods", "odp", "epub", "mobi", "log", "json", "xml", "html", "htm",
    }:
        return "doc"
    return "other"


def type_label(t: str, name: str = "") -> str:
    return {
        "folder": "文件夹",
        "pic": "图片",
        "video": "视频",
        "audio": "音频",
        "doc": "文档",
    }.get(t, (name.rsplit(".", 1)[-1].upper() + " 文件") if "." in name else "文件")


def local_safe_name(name: str, fallback: str = "未命名") -> str:
    """把云端名称转换为安全的本地文件名（不改变常见名称）。"""
    cleaned = name.replace("/", "_").replace("\x00", "")
    if cleaned in ("", ".", ".."):
        return fallback
    return cleaned


def unique_path(directory, filename: str):
    """在 directory 下生成不冲突的路径：name.ext, name (1).ext, ..."""
    from pathlib import Path

    directory = Path(directory)
    candidate = directory / local_safe_name(filename)
    if not candidate.exists():
        return candidate
    stem, dot, ext = candidate.name.rpartition(".")
    if not dot:
        stem, ext = candidate.name, ""
    i = 1
    while True:
        suffix = f" ({i})" + (f".{ext}" if ext else "")
        path = directory / f"{stem}{suffix}"
        if not path.exists():
            return path
        i += 1
