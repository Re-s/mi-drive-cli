"""小米云盘 API 客户端（对应 Android 版 com.miui.newmidrive 的云盘能力）。

主要接口（均位于 https://i.mi.com）：
- 容量:        GET  /status/alldetail
- 目录列表:    GET  /drive/v2/user/folders/children
- 搜索:        GET  /drive/v2/user/search
- 详情:        GET  /drive/v2/user/files/{id}；目录兜底 /folders/detail
- 新建目录:    POST /drive/v2/user/folders/create
- 重命名:      POST /drive/v2/user/records/rename
- 移动/复制/删除: POST /drive/v2/user/records/filemanager + taskquery 轮询
- 回收站:      GET  /drive/user/trash；POST .../{id}/restore、.../{id}/purge
- 上传:        /drive/v2/user/files/create -> KSS 分块 /upload_block_chunk -> /files/commit
- 下载:        /drive/v2/user/files/{id} 的 storage.downloadUrl，或 JSONP + POST meta 兜底
"""
from __future__ import annotations

import hashlib
import json
import logging
import mimetypes
import os
import re
import threading
import time
import uuid
from pathlib import Path
from typing import Callable
from urllib.parse import quote, urlsplit

import requests

from .auth import AuthService
from .errors import (
    ApiError,
    CancelledError,
    MiDriveError,
    NetworkError,
    SessionExpired,
    StorageError,
)
from .models import Item, Page, Quota, TrashItem
from .names import sanitize_name, validate_name
from .net import USER_AGENT, is_storage_url, parse_json_text, require_storage_url, safe_cookie_value

log = logging.getLogger(__name__)

BLOCK_SIZE = 4 * 1024 * 1024
# 不在此处设置单文件大小上限：是否可上传大文件由服务端决定。
KEEPALIVE_MS = 5 * 60 * 1000
ID_RE = re.compile(r"^(?:0|[1-9][0-9]*)$")

API_ERRORS = {
    10002: "名称无效，请检查是否包含特殊字符或长度超限",
    10008: "参数无效",
    11002: "文件或目录不存在，可能已被删除或移动",
    11003: "不能复制到原目录",
    11005: "目标位置已有同名项目",
    11010: "不能将目录移动到自身或其子目录",
    50005: "上传提交失败，请稍后重试",
}


def _now_ms() -> int:
    return int(time.time() * 1000)


class _SpecExpired(Exception):
    pass


class MiDriveClient:
    """线程安全的云盘客户端。"""

    def __init__(self, auth_service: AuthService, auth: dict | None = None):
        self.auth_service = auth_service
        self.auth = dict(auth) if auth is not None else auth_service.load()
        if not self.auth:
            raise SessionExpired("尚未登录")
        self._lock = threading.RLock()

    # ================================================================== HTTP 底层
    def _refresh_locked(self) -> None:
        if not self.auth.get("passToken"):
            raise SessionExpired()
        log.info("刷新云服务会话")
        new_auth = self.auth_service.refresh_session(self.auth)
        self.auth = new_auth
        log.info("云服务会话已刷新")

    def _capture_token_locked(self, response: requests.Response) -> None:
        token = response.cookies.get("serviceToken")
        if token and token != self.auth.get("serviceToken"):
            try:
                token = safe_cookie_value(token, "serviceToken")
            except ApiError:
                return
            self.auth["serviceToken"] = token
            self.auth["serviceTokenIssuedAtMs"] = _now_ms()
            log.debug("已更新临时会话令牌")
            try:
                self.auth_service.save(self.auth)
            except MiDriveError:
                pass

    def _keepalive_locked(self) -> None:
        """每 5 分钟续期一次短期令牌，避免请求过程中频繁 401。"""
        issued = int(self.auth.get("serviceTokenIssuedAtMs") or 0)
        if issued and _now_ms() - issued < KEEPALIVE_MS:
            return
        log.debug("检查临时令牌是否需要续期")
        try:
            response = requests.get(
                "https://i.mi.com/status/lite/setting",
                params={"type": "AutoRenewal", "inactiveTime": "10"},
                cookies={"userId": self.auth["userId"], "serviceToken": self.auth["serviceToken"]},
                headers={"User-Agent": USER_AGENT},
                allow_redirects=False,
                timeout=(10, 15),
            )
        except requests.RequestException as exc:
            log.warning("临时令牌保活网络异常：%s", type(exc).__name__)
            raise NetworkError("无法连接小米云服务，请检查网络") from None
        log.debug("临时令牌保活响应 HTTP %s", response.status_code)
        if response.status_code == 401:
            log.info("临时令牌保活返回 401，刷新会话")
            self._refresh_locked()
            return
        if response.status_code != 200:
            log.warning("临时令牌保活失败：HTTP %s", response.status_code)
            return
        try:
            data = parse_json_text(response.text)
        except ApiError:
            log.warning("临时令牌保活响应无法解析")
            return
        if data.get("R") == 401 or data.get("code") == 401:
            log.info("临时令牌保活返回 401，刷新会话")
            self._refresh_locked()
            return
        token = response.cookies.get("serviceToken")
        if token:
            try:
                self.auth["serviceToken"] = safe_cookie_value(token, "serviceToken")
                self.auth["serviceTokenIssuedAtMs"] = _now_ms()
                log.debug("已续期临时会话令牌")
                self.auth_service.save(self.auth)
            except MiDriveError:
                pass

    @staticmethod
    def _error_text(data: dict) -> str:
        for key in ("desc", "description", "message", "errMessage", "reason", "D"):
            value = data.get(key)
            if isinstance(value, str) and value.strip():
                return value.strip()
        return ""

    @staticmethod
    def _error_message(code, data: dict) -> str:
        # 服务端返回的描述更贴近实际场景（同一个错误码在不同接口下含义可能不同），
        # 有服务端原文时优先展示，缺失时再回退到本地错误码映射。
        desc = MiDriveClient._error_text(data)
        if desc:
            return desc
        base = API_ERRORS.get(code)
        if base:
            return base
        return f"小米云盘操作失败（代码 {code}）"

    @staticmethod
    def _request_parent_id(params: dict | None, form: dict | None) -> str:
        """提取非敏感的 parentId 供调试日志确认目标目录，不记录其他参数值。"""
        for source in (form, params):
            if not isinstance(source, dict):
                continue
            for key in ("parentId", "parent_id"):
                value = source.get(key)
                if isinstance(value, (str, int)) and str(value):
                    return str(value)
        data = (form or {}).get("data") if isinstance(form, dict) else None
        if isinstance(data, str) and data.lstrip().startswith("{"):
            try:
                parsed = json.loads(data)
            except (TypeError, ValueError):
                parsed = None
            if isinstance(parsed, dict):
                value = parsed.get("parentId") or parsed.get("parent_id")
                if isinstance(value, (str, int)) and str(value):
                    return str(value)
        return ""

    def _request(
        self,
        method: str,
        path: str,
        *,
        params: dict | None = None,
        form: dict | None = None,
        timeout: int = 30,
        write: bool = False,
    ) -> dict:
        if not path.startswith("/"):
            raise ValueError("path must start with /")
        method_upper = method.upper()
        if log.isEnabledFor(logging.DEBUG):
            log.debug(
                "API 请求 %s %s attempt=%d/2 timeout=%ss params=%s form_keys=%s parent_id=%s write=%s",
                method_upper,
                path,
                1,
                timeout,
                sorted(params) if params else [],
                sorted(form) if form else [],
                self._request_parent_id(params, form) or "-",
                write,
            )
        with self._lock:
            last_auth_error: Exception | None = None
            for attempt in range(2):
                if attempt == 0:
                    self._keepalive_locked()
                if attempt > 0:
                    log.debug("API 请求 %s %s 第 %d 次尝试", method_upper, path, attempt + 1)
                token = self.auth["serviceToken"]
                cookies = {"userId": self.auth["userId"], "serviceToken": token}
                data = None
                if form is not None:
                    data = {k: str(v) for k, v in form.items()}
                    data["serviceToken"] = token
                elif method_upper == "POST":
                    data = {"serviceToken": token}
                started = time.monotonic()
                try:
                    response = requests.request(
                        method_upper,
                        "https://i.mi.com" + path,
                        params=params,
                        data=data,
                        cookies=cookies,
                        headers={"User-Agent": USER_AGENT, "Referer": "https://i.mi.com/drive"},
                        allow_redirects=False,
                        timeout=(10, timeout),
                    )
                except requests.RequestException as exc:
                    log.warning(
                        "API 请求 %s %s 网络异常：%s（%.0f ms）",
                        method_upper,
                        path,
                        type(exc).__name__,
                        (time.monotonic() - started) * 1000,
                    )
                    suffix = "，操作结果未知，请刷新后确认" if write else ""
                    raise NetworkError("网络连接中断，请检查网络后重试" + suffix) from None
                elapsed_ms = (time.monotonic() - started) * 1000
                log.debug(
                    "API 响应 %s %s -> HTTP %s（%.0f ms）",
                    method_upper,
                    path,
                    response.status_code,
                    elapsed_ms,
                )

                if response.status_code == 401:
                    if attempt == 0:
                        log.info("API 请求 %s %s 返回 401，刷新会话后重试", method_upper, path)
                        self._refresh_locked()
                        continue
                    raise SessionExpired()
                if response.status_code != 200:
                    if response.status_code in (301, 302, 303, 307, 308):
                        # 被重定向到账号登录页，说明会话失效
                        if attempt == 0:
                            log.info("API 请求 %s %s 被重定向到登录页，刷新会话后重试", method_upper, path)
                            self._refresh_locked()
                            continue
                        raise SessionExpired()
                    log.warning(
                        "API 请求 %s %s 返回异常 HTTP %s（%.0f ms）",
                        method_upper,
                        path,
                        response.status_code,
                        elapsed_ms,
                    )
                    raise ApiError(f"小米云服务返回异常（HTTP {response.status_code}）")
                try:
                    body = parse_json_text(response.text)
                except ApiError:
                    if attempt == 0 and ("login" in response.url.lower() or "<html" in response.text[:200].lower()):
                        log.info("API 请求 %s %s 返回登录页面，刷新会话后重试", method_upper, path)
                        self._refresh_locked()
                        continue
                    log.warning("API 请求 %s %s 响应不是有效 JSON", method_upper, path)
                    raise
                code = body.get("code")
                legacy = body.get("R")
                if code == 401 or legacy == 401:
                    if attempt == 0:
                        log.info("API 请求 %s %s 返回业务 401，刷新会话后重试", method_upper, path)
                        self._refresh_locked()
                        continue
                    raise SessionExpired()
                self._capture_token_locked(response)
                effective = code if code is not None else legacy
                if effective not in (0, None):
                    try:
                        code_int = int(effective)
                    except (TypeError, ValueError):
                        code_int = None
                    message = self._error_message(code_int if code_int is not None else effective, body)
                    log.warning(
                        "API 请求 %s %s 业务错误 code=%s：%s（%.0f ms）",
                        method_upper,
                        path,
                        effective,
                        message,
                        elapsed_ms,
                    )
                    raise ApiError(message, code_int)
                payload = body.get("data") if "data" in body else body.get("D")
                log.debug(
                    "API 请求 %s %s 完成（%.0f ms）",
                    method_upper,
                    path,
                    elapsed_ms,
                )
                return payload if isinstance(payload, dict) else {}
            if last_auth_error:
                raise last_auth_error
            raise SessionExpired()

    # ================================================================== 基础接口
    def quota(self) -> Quota:
        data = self._request("GET", "/status/alldetail")
        total = _as_int(data.get("totalQuota"))
        used = _as_int(data.get("used"))

        def detail_bytes(keys: tuple[str, ...]) -> int:
            detail = data.get("usedDetail")
            if not isinstance(detail, dict):
                return 0
            lowered = {str(k).lower(): v for k, v in detail.items()}
            for key in keys:
                if key.lower() in lowered:
                    value = lowered[key.lower()]
                    if isinstance(value, dict):
                        return _as_int(value.get("size"))
                    return _as_int(value)
            return 0

        drive_used = detail_bytes(("Drive",))
        gallery_used = detail_bytes(("GalleryImage", "Gallery"))
        return Quota(total=total, used=used, drive_used=drive_used, gallery_used=gallery_used)

    @staticmethod
    def _parse_page(data: dict, parent_id: str = "0") -> Page:
        records = data.get("records")
        if not isinstance(records, list):
            raise ApiError("云盘返回的列表数据格式异常")
        items = [Item.from_api(r, fallback_parent=parent_id) for r in records if isinstance(r, dict)]
        return Page(
            items=items,
            has_more=bool(data.get("hasMore")),
            cursor=str(data.get("cursor") or ""),
            total=_as_int(data.get("allCount")) or len(items),
            raw=data,
        )

    def list_children(self, parent_id: str = "0", page: int = 1, limit: int = 100) -> Page:
        parent_id = self._check_id(parent_id)
        limit = max(1, min(int(limit), 500))
        data = self._request(
            "GET",
            "/drive/v2/user/folders/children",
            params={
                "parentId": parent_id,
                "pageNo": max(1, int(page)),
                "limit": limit,
                "order": "NAME",
                "reverse": "true",
                "type": "",
            },
        )
        return self._parse_page(data, parent_id)

    def search(self, query: str, page: int = 1, limit: int = 100) -> Page:
        query = (query or "").strip()
        if not query:
            raise ApiError("搜索关键词不能为空")
        limit = max(1, min(int(limit), 500))
        data = self._request(
            "GET",
            "/drive/v2/user/search",
            params={
                "pageNo": max(1, int(page)),
                "limit": limit,
                "order": "NAME",
                "reverse": "true",
                "type": "",
                "queryString": query,
                "label": "",
            },
        )
        return self._parse_page(data)

    @staticmethod
    def _check_id(value) -> str:
        item_id = str(value if value is not None else "")
        if not ID_RE.fullmatch(item_id):
            raise ApiError("云盘 ID 格式异常")
        return item_id

    def _detail_raw(self, item_id: str, *, allow_folder: bool = True) -> dict:
        item_id = self._check_id(item_id)
        try:
            data = self._request("GET", f"/drive/v2/user/files/{item_id}")
        except ApiError as e:
            if e.code != 11002 or not allow_folder:
                raise
            data = self._request("GET", "/drive/v2/user/folders/detail", params={"id": item_id})
        if not isinstance(data, dict) or self._check_id(data.get("id")) != item_id:
            raise ApiError("云盘返回了不一致的文件 ID")
        return data

    def get_info(self, item_id: str) -> Item:
        item_id = self._check_id(item_id)
        if item_id == "0":
            return Item(id="0", parent_id="0", name="/", type="folder")
        data = self._detail_raw(item_id)
        item = Item.from_api(data)
        if not item.name:
            raise ApiError("云盘返回的文件信息不完整")
        return item

    def create_folder(self, name: str, parent_id: str = "0") -> Item:
        if not validate_name(name):
            raise ApiError("名称无效，请检查是否包含特殊字符或长度超限", 10002)
        parent_id = self._check_id(parent_id)
        data = self._request(
            "POST",
            "/drive/v2/user/folders/create",
            form={"name": name, "parentId": parent_id},
            write=True,
        )
        if isinstance(data.get("id"), (str, int)):
            item = Item.from_api(data, fallback_parent=parent_id)
            if not item.name:
                item.name = name
            item.type = "folder"
            return item
        # 某些返回结构把目录放在 records 或嵌套对象里
        if isinstance(data.get("record"), dict):
            item = Item.from_api(data["record"], fallback_parent=parent_id)
            item.type = "folder"
            return item
        raise ApiError("创建目录响应缺少目录 ID")

    def rename(self, item_id: str, new_name: str) -> dict:
        item_id = self._check_id(item_id)
        if item_id == "0":
            raise ApiError("不能重命名根目录")
        if not validate_name(new_name):
            raise ApiError("名称无效，请检查是否包含特殊字符或长度超限", 10002)
        self._request(
            "POST",
            "/drive/v2/user/records/rename",
            form={"id": item_id, "newName": new_name, "channel": "WEB"},
            write=True,
        )
        return {"id": item_id, "name": new_name}

    def _get_item_type(self, item_id: str) -> str:
        try:
            return self.get_info(item_id).type
        except ApiError as e:
            if e.code == 11002:
                raise
            raise

    def _manage(self, operation: str, item_id: str, parent_id: str | None = None) -> dict:
        item_id = self._check_id(item_id)
        if item_id == "0":
            raise ApiError("此操作不适用于根目录")
        item_type = self._get_item_type(item_id)
        record: dict = {"id": item_id, "type": item_type or "other"}
        if parent_id is not None:
            record["parentId"] = self._check_id(parent_id)
        task = self._request(
            "POST",
            "/drive/v2/user/records/filemanager",
            form={
                "operateType": operation,
                "operateRecords": json.dumps([record], ensure_ascii=False, separators=(",", ":")),
            },
            write=True,
        )
        task_id = task.get("taskId")
        if task_id in (None, ""):
            raise ApiError("云盘未返回任务 ID，操作结果未知，请刷新后确认")
        interval = task.get("interval")
        try:
            delay = min(5.0, max(0.2, float(interval) / 1000.0))
        except (TypeError, ValueError):
            delay = 0.2
        deadline = time.monotonic() + 120
        while time.monotonic() < deadline:
            try:
                result = self._request(
                    "GET",
                    "/drive/v2/user/records/taskquery",
                    params={"taskId": task_id},
                )
            except NetworkError:
                raise
            status = str(result.get("status") or "").upper()
            if status in ("RUNNING", "PENDING", "INIT", "WAITING", "PROCESSING", ""):
                time.sleep(delay)
                continue
            failures = result.get("failedRecords") or result.get("failRecords") or []
            if isinstance(failures, list) and failures:
                first = failures[0] if isinstance(failures[0], dict) else {}
                f = {
                    "desc": first.get("errMessage") or first.get("message") or first.get("reason") or "",
                    "errCode": first.get("errCode") or first.get("code"),
                }
                code = _as_int(f["errCode"], -1)
                if code == 11002 and operation in ("MOVE", "COPY"):
                    raise ApiError(self._error_message(code, f), code)
                raise ApiError(self._error_message(code, f), code if code else None)
            err_code = result.get("errCode")
            if status in ("SUCCESS", "PARTIAL_SUCCESS", "COMPLETED") and not err_code:
                return {"sourceId": item_id, "operation": operation, "status": "SUCCESS"}
            f = {
                "desc": result.get("errMessage") or result.get("message") or "",
                "errCode": err_code,
            }
            code = _as_int(err_code, -1)
            raise ApiError(self._error_message(code if code != -1 else -1, f), code if code not in (-1, None) else None)
        raise ApiError("等待云盘任务超时，任务可能仍在执行，请刷新后确认")

    def move(self, item_id: str, parent_id: str) -> dict:
        return self._manage("MOVE", item_id, parent_id)

    def copy(self, item_id: str, parent_id: str) -> dict:
        return self._manage("COPY", item_id, parent_id)

    def trash(self, item_id: str) -> dict:
        return self._manage("DELETE", item_id)

    def list_trash(self, cursor: str = "") -> Page:
        data = self._request("GET", "/drive/user/trash", params={"cursor": cursor or ""})
        records = data.get("list")
        if not isinstance(records, list):
            records = data.get("records") if isinstance(data.get("records"), list) else []
        items = [TrashItem.from_api(r) for r in records if isinstance(r, dict)]
        return Page(
            items=items,
            has_more=bool(data.get("hasMore")),
            cursor=str(data.get("cursor") or ""),
            total=_as_int(data.get("allCount")) or len(items),
            raw=data,
        )

    def restore(self, item_id: str) -> dict:
        item_id = self._check_id(item_id)
        if item_id == "0":
            raise ApiError("无效的回收站项目 ID")
        self._request("POST", f"/drive/user/trash/{item_id}/restore", form={}, write=True)
        return {"id": item_id, "status": "SUCCESS"}

    def purge(self, item_id: str) -> dict:
        item_id = self._check_id(item_id)
        if item_id == "0":
            raise ApiError("无效的回收站项目 ID")
        self._request("POST", f"/drive/user/trash/{item_id}/purge", form={}, write=True)
        return {"id": item_id, "status": "SUCCESS"}

    # ================================================================== 下载
    def _resolve_download_specs(self, item_id: str, item: Item | None) -> list[tuple[str, str | None]]:
        """返回 (url, post_meta) 候选列表；直接地址优先，JSONP+POST 兜底。"""
        specs: list[tuple[str, str | None]] = []
        direct_seen = False
        log.debug("解析下载地址 item_id=%s", item_id)
        try:
            data = self._detail_raw(item_id)
            storage = data.get("storage") if isinstance(data.get("storage"), dict) else {}
            direct = storage.get("downloadUrl")
            if isinstance(direct, str) and direct and is_storage_url(direct):
                specs.append((direct, None))
                direct_seen = True
                log.debug("获得直链下载地址 item_id=%s", item_id)
        except ApiError as e:
            if e.code != 11002:
                raise
        # JSONP + POST meta 兜底（兼容不返回 downloadUrl 的账号/文件）
        log.debug("尝试获取备用下载地址 item_id=%s", item_id)
        try:
            ids_json = json.dumps([self._check_id(item_id)])
            data = self._request(
                "GET",
                "/drive/v2/user/files/download",
                params={"ids": ids_json, "jsonpCallback": "miCb"},
            )
            loads = data.get("downLoads") or data.get("downloads") or []
            entry = loads[0] if isinstance(loads, list) and loads and isinstance(loads[0], dict) else {}
            jsonp = entry.get("jsonpUrl")
            if isinstance(jsonp, str) and is_storage_url(jsonp):
                try:
                    resp = requests.get(
                        jsonp,
                        headers={"User-Agent": USER_AGENT},
                        timeout=(10, 30),
                        allow_redirects=False,
                    )
                except requests.RequestException:
                    resp = None
                if resp is not None and resp.status_code == 200:
                    try:
                        payload = parse_json_text(resp.text)
                    except ApiError:
                        payload = {}
                    url = payload.get("url")
                    meta = payload.get("meta")
                    if isinstance(url, str) and is_storage_url(url) and isinstance(meta, str) and meta:
                        if not direct_seen or url != specs[0][0]:
                            specs.append((url, meta))
        except (ApiError, NetworkError):
            if direct_seen:
                pass
            else:
                raise
        if not specs:
            log.warning("未获得可用下载地址 item_id=%s", item_id)
            raise StorageError("无法获取文件下载地址，请稍后重试")
        log.debug("下载地址候选数 item_id=%s count=%d", item_id, len(specs))
        return specs

    def _stream_to_file(
        self,
        url: str,
        meta: str | None,
        dest: Path,
        item: Item,
        on_progress: Callable[[int, int], None] | None,
        cancel_event: threading.Event | None,
    ) -> None:
        expected_size = int(item.size or 0)
        expected_sha1 = (item.sha1 or "").lower()
        dest.parent.mkdir(parents=True, exist_ok=True)
        tmp = dest.with_name(f".{dest.name}.{uuid.uuid4().hex[:8]}.part")
        method = requests.post if meta is not None else requests.get
        kwargs: dict = {
            "stream": True,
            "allow_redirects": False,
            "headers": {"User-Agent": USER_AGENT},
            "timeout": (10, 120),
        }
        if meta is not None:
            kwargs["data"] = {"meta": meta}
        digest = hashlib.sha1()
        log.debug(
            "下载数据流开始 item_id=%s name=%r expected_size=%d method=%s",
            item.id,
            item.name,
            expected_size,
            "POST" if meta is not None else "GET",
        )
        try:
            try:
                response = method(url, **kwargs)
            except requests.RequestException as exc:
                log.warning("下载连接异常 item_id=%s：%s", item.id, type(exc).__name__)
                raise NetworkError("下载连接中断，请检查网络后重试") from None
            with response:
                log.debug("下载数据流响应 item_id=%s HTTP %s", item.id, response.status_code)
                if response.status_code in (401, 403, 404, 410):
                    log.warning("下载地址已失效 item_id=%s HTTP %s", item.id, response.status_code)
                    raise _SpecExpired(f"HTTP {response.status_code}")
                if response.status_code != 200:
                    log.warning("下载失败 item_id=%s HTTP %s", item.id, response.status_code)
                    raise StorageError(f"文件下载失败（HTTP {response.status_code}）")
                length = response.headers.get("Content-Length")
                total = _as_int(length) if length and length.isdigit() and int(length) > 0 else expected_size
                if expected_size and total and total != expected_size:
                    # 以服务端声明为准，但记录预期大小用于最终校验
                    log.debug(
                        "下载响应大小与预期不一致 item_id=%s expected=%d response=%d",
                        item.id,
                        expected_size,
                        total,
                    )
                    total = expected_size
                done = 0
                with open(tmp, "wb") as f:
                    for chunk in response.iter_content(256 * 1024):
                        if cancel_event is not None and cancel_event.is_set():
                            raise CancelledError()
                        if not chunk:
                            continue
                        f.write(chunk)
                        digest.update(chunk)
                        done += len(chunk)
                        if on_progress:
                            on_progress(done, total or done)
                    f.flush()
                    os.fsync(f.fileno())
            if cancel_event is not None and cancel_event.is_set():
                raise CancelledError()
            if expected_size and done != expected_size:
                log.warning(
                    "下载大小校验失败 item_id=%s expected=%d actual=%d",
                    item.id,
                    expected_size,
                    done,
                )
                raise StorageError(f"文件大小校验失败（预期 {expected_size} 字节，实际 {done} 字节）")
            actual_sha1 = digest.hexdigest()
            if expected_sha1 and re.fullmatch(r"[0-9a-f]{40}", expected_sha1) and actual_sha1 != expected_sha1:
                log.warning("下载 SHA-1 校验失败 item_id=%s", item.id)
                raise StorageError("文件 SHA-1 校验失败，下载内容可能已损坏，请重试")
            os.replace(tmp, dest)
            log.info("文件下载完成 item_id=%s size=%d", item.id, done)
            if on_progress:
                on_progress(done, expected_size or done)
        except requests.RequestException as exc:
            log.warning("下载过程中网络中断 item_id=%s：%s", item.id, type(exc).__name__)
            raise NetworkError("下载过程中网络中断，请重试") from None
        finally:
            try:
                if tmp.exists():
                    tmp.unlink()
            except OSError:
                pass

    def download(
        self,
        file_id: str,
        dest_path: str | os.PathLike,
        on_progress: Callable[[int, int], None] | None = None,
        cancel_event: threading.Event | None = None,
    ) -> Item:
        item_id = self._check_id(file_id)
        dest = Path(dest_path)
        item = self.get_info(item_id)
        if item.is_folder:
            raise ApiError("文件夹不能直接下载，请递归下载其中的文件")
        last_error: Exception | None = None
        specs: list[tuple[str, str | None]] = []
        for round_no in range(2):
            if cancel_event is not None and cancel_event.is_set():
                raise CancelledError()
            log.debug("下载尝试 item_id=%s round=%d/2", item_id, round_no + 1)
            if round_no == 0 or not specs:
                specs = self._resolve_download_specs(item_id, item)
            retry_round = False
            for url, meta in specs:
                try:
                    self._stream_to_file(url, meta, dest, item, on_progress, cancel_event)
                    return item
                except _SpecExpired as e:
                    last_error = StorageError("文件下载地址已过期，正在重试…")
                    continue
                except NetworkError as e:
                    last_error = e
                    retry_round = True
                    break
            if not retry_round:
                break
        if isinstance(last_error, CancelledError):
            raise last_error
        if isinstance(last_error, MiDriveError) and last_error.message != "文件下载地址已过期，正在重试…":
            raise last_error
        raise StorageError("下载失败：下载地址已失效或文件不可访问，请稍后重试")

    # ================================================================== 上传
    def _hash_blocks(
        self,
        local_path: Path,
        size: int,
        on_progress: Callable[[int, int, str], None] | None,
        cancel_event: threading.Event | None,
    ) -> tuple[str, list[dict]]:
        whole = hashlib.sha1()
        blocks: list[dict] = []
        read_total = 0
        last_report = 0.0
        log.debug(
            "开始计算上传校验 file=%r size=%d blocks=%d",
            local_path.name,
            size,
            (size + BLOCK_SIZE - 1) // BLOCK_SIZE,
        )
        with open(local_path, "rb") as f:
            while True:
                chunk = f.read(BLOCK_SIZE)
                if not chunk:
                    break
                if cancel_event is not None and cancel_event.is_set():
                    raise CancelledError()
                whole.update(chunk)
                blocks.append(
                    {
                        "sha1": hashlib.sha1(chunk).hexdigest(),
                        "md5": hashlib.md5(chunk).hexdigest(),
                        "size": len(chunk),
                    }
                )
                read_total += len(chunk)
                now = time.monotonic()
                if on_progress and (now - last_report > 0.08 or read_total >= size):
                    last_report = now
                    on_progress(read_total, size, "hash")
        if not blocks:
            raise StorageError("小米云盘不支持上传空文件")
        if read_total != size:
            log.warning("上传校验失败：文件大小发生变化 file=%r expected=%d actual=%d", local_path.name, size, read_total)
            raise StorageError("读取文件时内容大小发生变化，已取消上传")
        log.debug("上传校验完成 file=%r blocks=%d sha1_prefix=%s", local_path.name, len(blocks), whole.hexdigest()[:8])
        return whole.hexdigest(), blocks

    def _upload_block(
        self,
        node_url: str,
        data: bytes,
        file_meta: str,
        block_meta: str,
        on_bytes: Callable[[int], None],
        cancel_event: threading.Event | None,
    ) -> str:
        """上传一个 <=4MiB 的分块；返回 commit_meta。"""
        chunk_pos = 0
        kss_upload_id: str | None = None
        host = urlsplit(node_url).netloc
        for attempt in range(64):
            if cancel_event is not None and cancel_event.is_set():
                raise CancelledError()
            if chunk_pos >= len(data):
                raise StorageError("KSS 分块上传偏移异常")
            url = (
                node_url.rstrip("/")
                + f"/upload_block_chunk?chunk_pos={chunk_pos}&&file_meta={quote(file_meta, safe='')}"
                + f"&block_meta={quote(block_meta, safe='')}"
            )
            if kss_upload_id:
                url += f"&upload_id={quote(kss_upload_id, safe='')}"
            require_storage_url(url, "KSS 上传节点地址不受信任")
            log.debug(
                "KSS 分块上传 host=%s offset=%d size=%d 尝试=%d/64",
                host,
                chunk_pos,
                len(data),
                attempt + 1,
            )
            try:
                resp = requests.post(
                    url,
                    data=data[chunk_pos:],
                    headers={"Content-Type": "application/octet-stream", "User-Agent": USER_AGENT},
                    timeout=(10, 120),
                    allow_redirects=False,
                )
            except requests.RequestException as exc:
                log.warning("KSS 分块连接中断 host=%s offset=%d：%s", host, chunk_pos, type(exc).__name__)
                raise NetworkError("分块上传连接中断") from None
            log.debug("KSS 分块响应 host=%s offset=%d HTTP %s", host, chunk_pos, resp.status_code)
            if resp.status_code != 200:
                log.warning("KSS 分块上传失败 host=%s offset=%d HTTP %s", host, chunk_pos, resp.status_code)
                raise StorageError(f"分块上传失败（HTTP {resp.status_code}）")
            try:
                payload = parse_json_text(resp.text)
            except ApiError:
                log.warning("KSS 分块响应无法解析 host=%s offset=%d", host, chunk_pos)
                raise StorageError("存储节点返回了无法解析的响应") from None
            stat = payload.get("stat")
            if stat == "BLOCK_COMPLETED":
                log.debug("KSS 分块完成 host=%s offset=%d size=%d", host, chunk_pos, len(data))
                commit = payload.get("commit_meta")
                if not isinstance(commit, str) or not commit:
                    raise StorageError("存储节点未返回分块提交凭据")
                return commit
            if stat == "CONTINUE_UPLOAD":
                next_pos = payload.get("next_pos")
                try:
                    next_pos = int(next_pos)
                except (TypeError, ValueError):
                    log.warning("KSS 分块返回无效进度 host=%s offset=%d", host, chunk_pos)
                    raise StorageError("存储节点返回了无效的上传进度") from None
                if next_pos <= chunk_pos or next_pos > len(data):
                    log.warning(
                        "KSS 分块返回无效进度 host=%s offset=%d next_pos=%s size=%d",
                        host,
                        chunk_pos,
                        next_pos,
                        len(data),
                    )
                    raise StorageError("存储节点返回了无效的上传进度")
                upload_id = payload.get("upload_id")
                if isinstance(upload_id, str) and upload_id:
                    kss_upload_id = upload_id
                elif not kss_upload_id:
                    raise StorageError("存储节点未返回续传标识")
                log.debug("KSS 分块继续上传 host=%s next_pos=%d", host, next_pos)
                chunk_pos = next_pos
                if on_bytes:
                    on_bytes(chunk_pos)
                continue
            log.warning("KSS 分块上传失败 stat=%s host=%s offset=%d", stat or "UNKNOWN", host, chunk_pos)
            raise StorageError(f"分块上传失败（stat={stat or 'UNKNOWN'}）")
        log.warning("KSS 分块上传重试次数过多 host=%s size=%d", host, len(data))
        raise StorageError("分块上传重试次数过多")

    def upload(
        self,
        local_path: str | os.PathLike,
        parent_id: str = "0",
        name: str | None = None,
        on_progress: Callable[[int, int, str], None] | None = None,
        cancel_event: threading.Event | None = None,
    ) -> Item:
        src = Path(local_path)
        if not src.is_file():
            raise StorageError("上传源不是有效的本地文件")
        parent_id = self._check_id(parent_id)
        file_name = sanitize_name(name if name is not None else src.name)
        if not validate_name(file_name):
            raise ApiError("文件名无效，请重命名后再上传", 10002)
        try:
            stat = src.stat()
        except OSError as e:
            raise StorageError(f"无法读取本地文件：{e.strerror or e}") from None
        size = int(stat.st_size)
        if size <= 0:
            raise StorageError("小米云盘不支持上传空文件（0 字节）")
        log.info("上传开始 file=%r size=%d parent_id=%s", file_name, size, parent_id)
        mtime_ms = stat.st_mtime_ns // 1_000_000
        if on_progress:
            on_progress(0, size, "hash")
        whole_sha1, blocks = self._hash_blocks(src, size, on_progress, cancel_event)
        if cancel_event is not None and cancel_event.is_set():
            raise CancelledError()

        metadata = {
            "fileName": file_name,
            "size": size,
            "sha1": whole_sha1,
            "mimeType": mimetypes.guess_type(file_name)[0] or "application/octet-stream",
            "channel": "WEB",
            "parentId": parent_id,
            "localCreateTime": mtime_ms,
            "localModifyTime": mtime_ms,
            "exifInfo": {},
        }
        kss = {"block_infos": blocks, "splitSize": BLOCK_SIZE}
        options = {"temp": "false", "isClientUploadThumbnail": "false"}
        log.debug("创建云端上传任务 file=%r size=%d blocks=%d split_size=%d", file_name, size, len(blocks), BLOCK_SIZE)
        created = self._request(
            "POST",
            "/drive/v2/user/files/create",
            form={
                **options,
                "data": json.dumps(metadata, ensure_ascii=False, separators=(",", ":")),
                "kss": json.dumps(kss, ensure_ascii=False, separators=(",", ":")),
            },
            timeout=60,
            write=True,
        )
        if cancel_event is not None and cancel_event.is_set():
            raise CancelledError()

        # 秒传：云端已有相同内容
        if created.get("exists") is True or (created.get("uploadId") in (None, "") and created.get("id") not in (None, "")):
            file_id = created.get("id")
            if file_id in (None, ""):
                raise StorageError("秒传响应缺少文件 ID")
            if not created.get("exists") is True and not created.get("uploadId"):
                # 兼容只返回 id 的实现
                pass
            log.info("命中云端秒传 file=%r file_id=%s", file_name, file_id)
            return self._verify_upload(file_id, parent_id, size, whole_sha1)

        upload_id = created.get("uploadId")
        kss_info = created.get("kss")
        if upload_id in (None, "") or not isinstance(kss_info, dict):
            raise StorageError("创建上传响应不完整")
        kss_stat = kss_info.get("stat")
        if kss_stat is not None and str(kss_stat).upper() != "OK":
            raise StorageError(f"KSS 上传初始化失败（stat={kss_stat}）")
        file_meta = kss_info.get("file_meta")
        if not isinstance(file_meta, str) or not file_meta:
            raise StorageError("KSS 响应缺少 file_meta")
        nodes = kss_info.get("node_urls") or []
        metas = kss_info.get("block_metas")
        if not isinstance(nodes, list) or not nodes or not isinstance(metas, list):
            raise StorageError("KSS 响应缺少上传节点或分块信息")
        nodes = [str(n) for n in nodes if isinstance(n, str) and is_storage_url(n)]
        if not nodes:
            raise StorageError("KSS 响应没有可用的上传节点")
        if len(metas) != len(blocks):
            raise StorageError("KSS 返回的分块数量与本地文件不一致")
        log.debug("云端上传任务就绪 file=%r blocks=%d nodes=%d", file_name, len(blocks), len(nodes))

        commits: list[dict] = []
        uploaded = 0
        with open(src, "rb") as f:
            for index, (block, meta) in enumerate(zip(blocks, metas)):
                if cancel_event is not None and cancel_event.is_set():
                    raise CancelledError()
                if not isinstance(meta, dict):
                    raise StorageError("KSS 返回了无效的分块信息")
                chunk = f.read(BLOCK_SIZE)
                if len(chunk) != int(block["size"]) or hashlib.sha1(chunk).hexdigest() != block["sha1"]:
                    raise StorageError("上传期间本地文件发生变化，已取消上传")
                existed = meta.get("is_existed") in (1, True, "1")
                log.debug(
                    "上传分块 %d/%d file=%r offset=%d size=%d 云端已存在=%s",
                    index + 1,
                    len(blocks),
                    file_name,
                    uploaded,
                    len(chunk),
                    existed,
                )
                commit_meta = None
                if existed:
                    commit_meta = meta.get("commit_meta")
                    if not isinstance(commit_meta, str) or not commit_meta:
                        raise StorageError("云端已存在分块缺少 commit_meta")
                else:
                    block_meta = meta.get("block_meta")
                    if not isinstance(block_meta, str) or not block_meta:
                        raise StorageError("KSS 响应缺少 block_meta")
                    last_error: Exception | None = None
                    for node in nodes:
                        try:
                            commit_meta = self._upload_block(
                                node,
                                chunk,
                                file_meta,
                                block_meta,
                                (lambda pos: on_progress(uploaded + pos, size, "upload")) if on_progress else None,
                                cancel_event,
                            )
                            break
                        except (NetworkError, StorageError) as e:
                            log.warning("上传分块 %d/%d 节点失败：%s", index + 1, len(blocks), e.message)
                            last_error = e
                            continue
                    if commit_meta is None:
                        raise last_error or StorageError("所有上传节点均不可用")
                commits.append({"commit_meta": commit_meta})
                uploaded += len(chunk)
                if on_progress:
                    on_progress(uploaded, size, "upload")
        if not commits:
            raise StorageError("没有可提交的上传分块")

        log.debug("提交上传任务 file=%r commits=%d uploaded=%d", file_name, len(commits), uploaded)
        commit_resp = self._request(
            "POST",
            "/drive/v2/user/files/commit",
            form={
                **options,
                "parentId": parent_id,
                "uploadId": str(upload_id),
                "file_meta": file_meta,
                "commit_metas": json.dumps(commits, ensure_ascii=False, separators=(",", ":")),
            },
            timeout=60,
            write=True,
        )
        file_id = commit_resp.get("id")
        if file_id in (None, ""):
            raise StorageError("提交上传响应缺少文件 ID")
        item = self._verify_upload(file_id, parent_id, size, whole_sha1)
        log.info("上传完成 file=%r file_id=%s size=%d", file_name, file_id, size)
        return item

    def _verify_upload(self, file_id, parent_id: str, size: int, sha1: str) -> Item:
        file_id = self._check_id(file_id)
        log.debug("校验上传结果 file_id=%s expected_size=%d", file_id, size)
        try:
            info = self.get_info(file_id)
        except MiDriveError:
            raise StorageError("上传已完成，但校验云端记录失败，请刷新列表确认") from None
        if info.sha1 and info.sha1.lower() != sha1.lower():
            raise StorageError("上传校验失败：云端 SHA-1 与本地文件不一致")
        if info.size and info.size != size:
            raise StorageError("上传校验失败：云端文件大小与本地文件不一致")
        if info.parent_id and str(info.parent_id) != str(parent_id):
            raise StorageError("上传校验失败：云端文件所在目录与目标目录不一致")
        info.name = info.name or ""
        info.size = info.size or size
        info.sha1 = info.sha1 or sha1
        return info


def _as_int(value, default: int = 0) -> int:
    try:
        if value is None or isinstance(value, bool):
            return default
        return int(value)
    except (TypeError, ValueError):
        return default
