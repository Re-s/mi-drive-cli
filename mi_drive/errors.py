"""统一异常类型。"""
from __future__ import annotations


class MiDriveError(Exception):
    """所有客户端错误的基类。消息可直接展示给用户。"""

    def __init__(self, message: str, code: int | None = None):
        super().__init__(message)
        self.message = message
        self.code = code


class NetworkError(MiDriveError):
    """网络连接失败或超时。"""


class SessionExpired(MiDriveError):
    """登录会话失效，需要重新登录。"""

    def __init__(self, message: str = "登录会话已过期，请重新登录"):
        super().__init__(message, 401)


class AuthError(MiDriveError):
    """登录流程中的错误。"""


class QRExpired(AuthError):
    def __init__(self, message: str = "二维码已过期，请刷新重试"):
        super().__init__(message, 70031)


class VerificationRequired(AuthError):
    """小米账号要求先完成安全验证。"""

    def __init__(self, url: str | None = None):
        super().__init__("小米账号要求先完成安全验证，请在浏览器中处理后重试", None)
        self.url = url


class ApiError(MiDriveError):
    """小米服务返回的业务错误。"""

    def __init__(self, message: str, code: int | None = None):
        super().__init__(message, code)


class CancelledError(MiDriveError):
    """用户取消了正在进行的操作。"""

    def __init__(self, message: str = "已取消"):
        super().__init__(message, None)


class StorageError(MiDriveError):
    """上传/下载/校验过程中的错误。"""
