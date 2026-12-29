"""HTTP 辅助工具：安全 URL 校验、JSON/JSONP 解析。"""
from __future__ import annotations

import json
import re
from urllib.parse import urlparse

from .errors import ApiError, StorageError

USER_AGENT = (
    "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) "
    "Chrome/126.0.0.0 Safari/537.36 MiDriveLinux/1.0"
)

ACCOUNT_HOST_RE = re.compile(r"^https://(?:[a-z0-9-]+\.)*account\.xiaomi\.com/", re.I)
CLOUD_HOST = "i.mi.com"
STORAGE_DOMAINS = ("mi.com", "xiaomi.net", "xiaomi.com")


def parse_json_text(text: str) -> dict:
    """解析小米接口响应。兼容 ``&&&START&&&`` 前缀和 JSONP 包裹。"""
    if not isinstance(text, str):
        raise ApiError("服务返回了无法识别的数据", None)
    raw = text.strip()
    if raw.startswith("&&&START&&&"):
        raw = raw[len("&&&START&&&") :].strip()
    if raw.endswith(";"):
        raw = raw[:-1].strip()
    if not raw.startswith("{"):
        # JSONP: callback({...});
        m = re.match(r"^[A-Za-z_$][\w$]*\((.*)\)\s*;?$", raw, re.S)
        if m:
            raw = m.group(1).strip()
    try:
        data = json.loads(raw)
    except (ValueError, TypeError):
        raise ApiError("小米服务返回了无法解析的响应", None) from None
    if not isinstance(data, dict):
        raise ApiError("小米服务返回的数据格式异常", None)
    return data


def is_account_url(url: str) -> bool:
    return isinstance(url, str) and bool(ACCOUNT_HOST_RE.match(url)) and "\\" not in url and not any(c.isspace() for c in url)


def is_cloud_url(url: str) -> bool:
    try:
        p = urlparse(url)
    except ValueError:
        return False
    return p.scheme == "https" and (p.hostname or "").lower() == CLOUD_HOST


def is_storage_url(url: str) -> bool:
    try:
        p = urlparse(url)
    except ValueError:
        return False
    host = (p.hostname or "").lower()
    if p.scheme != "https" or not host:
        return False
    return any(host == d or host.endswith("." + d) for d in STORAGE_DOMAINS)


def require_storage_url(url, message: str = "小米服务返回了不受信任的存储地址") -> str:
    if not isinstance(url, str) or not is_storage_url(url) or any(c.isspace() for c in url):
        raise StorageError(message)
    return url


def safe_cookie_value(value, what: str = "登录凭据") -> str:
    if not isinstance(value, str) or not value or ";" in value or not re.fullmatch(r"[!-~]+", value):
        raise ApiError(f"{what}缺失或格式异常", None)
    return value
