"""小米账号登录、扫码会话与凭据持久化。

流程参考小米云盘 Android 客户端 / 小米云服务网页端：

1. ``GET https://i.mi.com/api/user/login`` 获取账号登录地址；
2. 携带设备 Cookie 访问登录地址（``_json=true``），拿到 ``_sign/qs/callback/...``；
3. ``GET https://account.xiaomi.com/longPolling/loginUrl`` 生成二维码与长轮询地址；
4. 手机小米账号扫码确认后，长轮询返回 STS ``location``；
5. ``GET https://i.mi.com/sts?...`` 换取 ``serviceToken`` 与 ``userId``；
6. 之后的云盘请求只使用 ``serviceToken`` + ``userId``，短期令牌失效时用
   ``passToken`` 静默续期。
"""
from __future__ import annotations

import json
import logging
import os
import threading
import time
import uuid
from dataclasses import dataclass, field
from pathlib import Path
from typing import Callable
from urllib.parse import urlsplit

import requests

from .errors import (
    ApiError,
    AuthError,
    NetworkError,
    QRExpired,
    SessionExpired,
    VerificationRequired,
)
from .net import (
    ACCOUNT_HOST_RE,
    USER_AGENT,
    is_account_url,
    is_cloud_url,
    parse_json_text,
    safe_cookie_value,
)

log = logging.getLogger(__name__)

CLOUD = "https://i.mi.com"
ACCOUNT = "https://account.xiaomi.com"
LOCALE = "zh_CN"
_ACCOUNT_HEADERS = {
    "Origin": ACCOUNT,
    "Referer": ACCOUNT + "/",
    "X-Requested-With": "XMLHttpRequest",
    "User-Agent": USER_AGENT,
}


@dataclass(frozen=True)
class QRLogin:
    """一次扫码登录会话。不要记录或输出 ``login_url``，它等同于临时登录凭据。"""

    qr_url: str
    login_url: str
    poll_url: str = field(repr=False)
    device_id: str = field(repr=False)
    timeout: int = 300
    issued_at: float = field(default_factory=time.monotonic)

    def remaining(self) -> int:
        return max(0, int(self.issued_at + self.timeout - time.monotonic()))


def _device_cookies(device_id: str) -> dict[str, str]:
    return {"deviceId": device_id, "pass_ua": "web", "uLocale": LOCALE}


class AuthService:
    """管理一个账号的登录会话；所有方法线程安全。"""

    def __init__(self, config_dir: str | os.PathLike | None = None):
        if config_dir is None:
            base = os.environ.get("XDG_CONFIG_HOME") or os.path.join(Path.home(), ".config")
            config_dir = os.path.join(base, "mi-drive-linux")
        self.config_dir = Path(config_dir)
        self.auth_path = self.config_dir / "auth.json"
        self._lock = threading.RLock()

    # ------------------------------------------------------------------ 持久化
    def load(self) -> dict | None:
        with self._lock:
            try:
                raw = self.auth_path.read_text(encoding="utf-8")
            except FileNotFoundError:
                return None
            except OSError as e:
                raise AuthError(f"无法读取登录凭据：{e.strerror or e}") from None
            try:
                data = json.loads(raw)
            except ValueError:
                raise AuthError("登录凭据文件已损坏，请重新登录") from None
            if not isinstance(data, dict):
                raise AuthError("登录凭据格式异常，请重新登录")
            for key in ("userId", "serviceToken", "deviceId"):
                try:
                    safe_cookie_value(data.get(key), "登录凭据")
                except ApiError:
                    raise AuthError("登录凭据不完整，请重新登录") from None
            if data.get("passToken") is not None:
                try:
                    safe_cookie_value(data.get("passToken"), "长期凭据")
                except ApiError:
                    raise AuthError("登录凭据格式异常，请重新登录") from None
            data["serviceTokenIssuedAtMs"] = int(data.get("serviceTokenIssuedAtMs") or 0)
            return data

    def save(self, auth: dict) -> None:
        with self._lock:
            try:
                self.config_dir.mkdir(mode=0o700, parents=True, exist_ok=True)
                tmp = self.auth_path.with_name(self.auth_path.name + f".tmp.{os.getpid()}")
                payload = {k: v for k, v in auth.items() if v is not None}
                fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
                try:
                    with os.fdopen(fd, "w", encoding="utf-8") as f:
                        json.dump(payload, f, ensure_ascii=False, indent=2)
                        f.flush()
                        os.fsync(f.fileno())
                except BaseException:
                    try:
                        tmp.unlink()
                    except OSError:
                        pass
                    raise
                os.chmod(tmp, 0o600)
                os.replace(tmp, self.auth_path)
            except OSError as e:
                raise AuthError(f"无法保存登录凭据：{e.strerror or e}") from None

    def clear(self) -> None:
        with self._lock:
            try:
                self.auth_path.unlink()
            except FileNotFoundError:
                pass
            except OSError:
                pass

    def has_saved_session(self) -> bool:
        return self.auth_path.exists()

    # ------------------------------------------------------------------ 会话校验与续期
    def check_session(self, auth: dict) -> bool:
        """在线检查短期令牌；成功时同时刷新 serviceToken。"""
        log.debug("检查已有登录会话")
        try:
            response = requests.get(
                CLOUD + "/status/lite/setting",
                params={"type": "AutoRenewal", "inactiveTime": "10"},
                cookies={"userId": auth["userId"], "serviceToken": auth["serviceToken"]},
                headers={"User-Agent": USER_AGENT},
                allow_redirects=False,
                timeout=(10, 20),
            )
        except requests.RequestException as exc:
            log.warning("会话检查网络异常：%s", type(exc).__name__)
            raise NetworkError("无法连接小米云服务，请检查网络") from None
        log.debug("会话检查响应 HTTP %s", response.status_code)
        if response.status_code == 401:
            return False
        if response.status_code != 200:
            log.warning("会话检查失败：HTTP %s", response.status_code)
            raise ApiError(f"小米云服务返回异常（HTTP {response.status_code}）")
        data = parse_json_text(response.text)
        if data.get("R") == 401 or data.get("code") == 401:
            return False
        code = data.get("code")
        if type(code) is int and code not in (0,):
            raise ApiError(self._error_text(data, "会话检查失败"), code)
        new_token = response.cookies.get("serviceToken")
        if new_token:
            try:
                auth["serviceToken"] = safe_cookie_value(new_token, "serviceToken")
                auth["serviceTokenIssuedAtMs"] = int(time.time() * 1000)
            except ApiError:
                pass
        return True

    @staticmethod
    def _error_text(data: dict, default: str) -> str:
        for key in ("desc", "description", "message"):
            value = data.get(key)
            if isinstance(value, str) and value.strip():
                return value.strip()
        return default

    def _check_result(self, data: dict) -> None:
        code = data.get("code")
        if code == 70031:
            raise QRExpired()
        security = data.get("securityStatus", 0)
        if security not in (0, None) or (data.get("notificationUrl") and code != 0):
            raise VerificationRequired(data.get("notificationUrl"))
        if type(code) is not int:
            raise AuthError("小米账号返回了无效的状态码")
        if code != 0:
            raise AuthError(self._error_text(data, f"小米账号返回错误（代码 {code}）"))

    def _get_account(self, url: str, *, expect_account_host: bool = True, **kwargs) -> requests.Response:
        if expect_account_host and not is_account_url(url):
            raise AuthError("小米账号返回了不受信任的登录地址，已中止")
        host = urlsplit(url).hostname or "unknown"
        path = urlsplit(url).path or "/"
        log.debug("账号服务请求 host=%s path=%s timeout=%s", host, path, kwargs.get("timeout"))
        try:
            response = requests.get(url, allow_redirects=False, headers=kwargs.pop("headers", _ACCOUNT_HEADERS), **kwargs)
            log.debug("账号服务响应 host=%s path=%s HTTP %s", host, path, response.status_code)
            return response
        except requests.Timeout:
            log.warning("账号服务请求超时 host=%s path=%s", host, path)
            raise NetworkError("连接小米账号服务超时，请重试") from None
        except requests.RequestException as exc:
            log.warning("账号服务连接异常 host=%s path=%s：%s", host, path, type(exc).__name__)
            raise NetworkError("无法连接小米账号服务，请检查网络") from None

    def _service_login(self, cookies: dict[str, str]) -> dict:
        """获取账号登录入口并取回登录引导 JSON。"""
        log.debug("获取小米账号登录入口")
        response = self._get_account(
            CLOUD + "/api/user/login",
            expect_account_host=False,
            params={"followUp": CLOUD + "/", "_locale": LOCALE},
            timeout=(10, 20),
        )
        if response.status_code != 200:
            raise AuthError(f"获取小米云登录入口失败（HTTP {response.status_code}）")
        boot = parse_json_text(response.text)
        if boot.get("code") not in (0, None):
            raise AuthError(self._error_text(boot, "获取小米云登录入口失败"))
        data = boot.get("data")
        login_url = data.get("loginUrl") if isinstance(data, dict) else None
        if not isinstance(login_url, str) or not login_url.startswith(ACCOUNT + "/pass/serviceLogin?"):
            raise AuthError("小米云服务返回的登录地址无效")
        if not is_account_url(login_url):
            raise AuthError("小米账号登录地址不受信任")
        log.debug("获取登录引导参数")
        response = self._get_account(login_url, params={"_json": "true"}, cookies=cookies, timeout=(10, 20))
        if response.status_code != 200:
            raise AuthError(f"获取登录参数失败（HTTP {response.status_code}）")
        return parse_json_text(response.text)

    def refresh_session(self, auth: dict) -> dict:
        """用 passToken 静默换取新的 serviceToken；失败抛 SessionExpired。"""
        with self._lock:
            pass_token = auth.get("passToken")
            if not pass_token:
                raise SessionExpired()
            log.info("尝试刷新登录会话")
            cookies = _device_cookies(auth["deviceId"])
            cookies.update(userId=auth["userId"], passToken=pass_token)
            try:
                result = self._service_login(cookies)
            except ApiError as e:
                raise SessionExpired(f"续期失败：{e.message}") from None
            if result.get("code") == 70016:
                log.info("登录会话已失效，需要重新登录")
                raise SessionExpired()
            self._check_result(result)
            new_pass = result.get("passToken")
            if new_pass:
                auth["passToken"] = safe_cookie_value(new_pass, "passToken")
            refreshed = self._finish_login(result, auth)
            log.info("登录会话刷新成功")
            return refreshed

    def _finish_login(self, result: dict, auth: dict) -> dict:
        if result.get("securityStatus") != 0:
            log.warning("登录需要额外安全验证")
            raise VerificationRequired(result.get("notificationUrl"))
        log.debug("处理登录回调并获取服务令牌")
        uid = str(result.get("userId") or auth.get("userId") or "")
        if auth.get("userId") and uid != str(auth["userId"]):
            raise AuthError("续期返回的账号与原账号不一致")
        location = result.get("location")
        if not isinstance(location, str) or not location.startswith(CLOUD + "/sts?") or not is_cloud_url(location):
            raise AuthError("小米账号返回的云服务回调地址无效")
        response = self._get_account(
            location,
            expect_account_host=False,
            headers={"Referer": ACCOUNT + "/", "User-Agent": USER_AGENT},
            timeout=(10, 20),
        )
        if response.status_code not in (200, 302):
            raise AuthError(f"小米云服务登录回调失败（HTTP {response.status_code}）")
        response_uid = response.cookies.get("userId") or uid
        if str(response_uid) != str(auth["userId"]):
            raise AuthError("小米云服务返回的账号与登录账号不一致")
        service_token = response.cookies.get("serviceToken")
        try:
            auth["serviceToken"] = safe_cookie_value(service_token, "serviceToken")
        except ApiError:
            raise AuthError("小米云服务未返回有效会话，请重试") from None
        auth["userId"] = str(auth["userId"])
        auth["serviceTokenIssuedAtMs"] = int(time.time() * 1000)
        self.save(auth)
        log.debug("登录回调完成，服务令牌已更新")
        return auth

    # ------------------------------------------------------------------ 启动恢复
    def restore(self, *, allow_refresh: bool = True) -> dict | None:
        """启动时恢复会话。凭据无效返回 None；网络异常抛 NetworkError。"""
        auth = self.load()
        if auth is None:
            return None
        try:
            if self.check_session(auth):
                self.save(auth)
                return auth
        except NetworkError:
            raise
        except ApiError:
            # 非 401 的业务错误不应导致凭据被丢弃，但当前会话不可用
            pass
        if allow_refresh and auth.get("passToken"):
            try:
                return self.refresh_session(auth)
            except SessionExpired:
                self.clear()
                return None
            except NetworkError:
                raise
        self.clear()
        return None

    # ------------------------------------------------------------------ 扫码登录
    def start_qr(self) -> QRLogin:
        """生成一次新的扫码登录会话。网络/账号错误抛 AuthError / NetworkError。"""
        log.info("开始获取扫码登录二维码")
        device_id = "wb_" + str(uuid.uuid4())
        cookies = _device_cookies(device_id)
        boot = self._service_login(cookies)
        if boot.get("code") != 70016:
            # 账号服务意外地直接返回了成功（例如已有 passToken Cookie，但此处不会发生）
            self._check_result(boot)
            raise AuthError("无法创建扫码登录会话，请稍后重试")
        fields = ("sid", "qs", "callback", "_sign", "serviceParam")
        if boot.get("sid") != "i.mi.com" or not all(isinstance(boot.get(k), str) for k in fields):
            raise AuthError("缺少小米云登录参数，请稍后重试")
        params = {k: boot[k] for k in fields}
        params.update(
            _locale=LOCALE,
            _qrsize="480",
            _dc=str(int(time.time() * 1000)),
            needTheme="false",
            showActiveX="false",
            bizDeviceType="",
        )
        response = self._get_account(
            ACCOUNT + "/longPolling/loginUrl",
            params=params,
            cookies=cookies,
            headers=_ACCOUNT_HEADERS,
            timeout=(10, 20),
        )
        if response.status_code != 200:
            raise AuthError(f"获取登录二维码失败（HTTP {response.status_code}）")
        data = parse_json_text(response.text)
        self._check_result(data)
        timeout = data.get("timeout")
        if type(timeout) is not int or not (0 < timeout <= 600):
            timeout = 300
        for key, value in (("qr", data.get("qr")), ("loginUrl", data.get("loginUrl")), ("lp", data.get("lp"))):
            if not isinstance(value, str) or not is_account_url(value) or "\\" in value or any(c.isspace() for c in value):
                raise AuthError("小米账号返回的扫码地址无效")
        log.info("扫码二维码已生成，有效期 %d 秒", timeout)
        return QRLogin(
            qr_url=data["qr"],
            login_url=data["loginUrl"],
            poll_url=data["lp"],
            device_id=device_id,
            timeout=timeout,
        )

    def poll_qr(self, qr: QRLogin, cancel_event: threading.Event | None = None) -> dict:
        """长轮询等待手机确认；成功后保存并返回登录凭据。"""
        log.info("等待手机扫码确认")
        deadline = qr.issued_at + qr.timeout + 5
        last_error: Exception | None = None
        for attempt in range(2):
            if cancel_event is not None and cancel_event.is_set():
                raise AuthError("已取消扫码登录")
            remaining = int(max(1, min(320, deadline - time.monotonic())))
            try:
                response = self._get_account(
                    qr.poll_url,
                    cookies=_device_cookies(qr.device_id),
                    headers=_ACCOUNT_HEADERS,
                    timeout=(10, remaining),
                )
            except NetworkError as e:
                last_error = e
                if attempt == 0 and time.monotonic() < deadline:
                    continue
                raise
            if response.status_code != 200:
                raise AuthError(f"二维码轮询失败（HTTP {response.status_code}）")
            result = parse_json_text(response.text)
            if result.get("code") == 70031:
                log.warning("扫码二维码已过期")
                raise QRExpired()
            if result.get("securityStatus", 0) != 0 or (result.get("notificationUrl") and result.get("code") != 0):
                log.warning("扫码确认后需要额外安全验证")
                raise VerificationRequired(result.get("notificationUrl"))
            code = result.get("code")
            if type(code) is not int or code != 0:
                log.warning("扫码登录失败，账号服务返回代码 %s", code)
                raise AuthError(self._error_text(result, f"扫码登录失败（代码 {code}）"))
            user_id = result.get("userId") or response.cookies.get("userId")
            pass_token = result.get("passToken") or response.cookies.get("passToken")
            try:
                user_id = str(int(str(user_id)))
            except (TypeError, ValueError):
                raise AuthError("小米账号未返回有效的用户 ID") from None
            try:
                pass_token = safe_cookie_value(pass_token, "passToken")
            except ApiError:
                raise AuthError("小米账号未返回长期登录凭据，请重试") from None
            auth = {
                "deviceId": qr.device_id,
                "userId": str(user_id),
                "passToken": pass_token,
                "serviceToken": "",
                "serviceTokenIssuedAtMs": 0,
                "createdAt": int(time.time() * 1000),
            }
            with self._lock:
                saved = self._finish_login(result, auth)
            log.info("扫码登录成功")
            return saved
        raise last_error or AuthError("扫码登录失败，请重试")

    # ------------------------------------------------------------------ Cookie 登录（备用）
    def login_with_tokens(self, service_token: str, user_id: str, pass_token: str = "") -> dict:
        """使用浏览器中已有的小米云 Cookie 登录（高级/备用）。"""
        service_token = (service_token or "").strip()
        user_id = (user_id or "").strip()
        pass_token = (pass_token or "").strip()
        try:
            user_id = str(int(user_id))
        except ValueError:
            raise AuthError("userId 应为小米账号的数字 ID") from None
        try:
            service_token = safe_cookie_value(service_token, "serviceToken")
            if pass_token:
                pass_token = safe_cookie_value(pass_token, "passToken")
        except ApiError as e:
            raise AuthError(e.message) from None
        auth = {
            "deviceId": "wb_" + str(uuid.uuid4()),
            "userId": user_id,
            "serviceToken": service_token,
            "serviceTokenIssuedAtMs": int(time.time() * 1000),
            "createdAt": int(time.time() * 1000),
        }
        if pass_token:
            auth["passToken"] = pass_token
        log.info("开始使用已有 Cookie 令牌登录")
        if self.check_session(auth):
            self.save(auth)
            log.info("已有 Cookie 令牌登录成功")
            return auth
        if pass_token:
            try:
                return self.refresh_session(auth)
            except SessionExpired:
                pass
            except NetworkError:
                raise
        log.warning("已有 Cookie 令牌已失效")
        raise AuthError("Cookie 已失效，请重新获取 serviceToken 和 userId")
