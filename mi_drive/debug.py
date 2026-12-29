"""运行时调试日志。

调试模式默认关闭，不影响正常使用的性能和输出。通过 ``--debug`` 启用后把日志同时
写入终端、最近日志缓冲区（供界面实时查看）和私有日志文件。日志只记录操作元数据，
不记录 Token、Cookie、扫码地址或请求表单内容。
"""
from __future__ import annotations

import logging
import os
import sys
import threading
from collections import deque
from logging.handlers import RotatingFileHandler
from pathlib import Path

LOGGER_NAME = "mi_drive"
_FORMAT = "%(asctime)s.%(msecs)03d %(levelname)-7s [%(threadName)s] %(name)s: %(message)s"
_DATE_FORMAT = "%H:%M:%S"
MAX_MEMORY_LINES = 1500
MAX_LOG_BYTES = 2 * 1024 * 1024
LOG_BACKUPS = 2

_lock = threading.RLock()
_history: deque[str] = deque(maxlen=MAX_MEMORY_LINES)
_enabled = False
_log_path: Path | None = None


class _MemoryHandler(logging.Handler):
    def emit(self, record: logging.LogRecord) -> None:
        try:
            line = self.format(record)
        except Exception:
            self.handleError(record)
            return
        with _lock:
            _history.append(line)


def default_log_path() -> Path:
    base = os.environ.get("XDG_STATE_HOME") or os.path.join(str(Path.home()), ".local", "state")
    return Path(base) / "mi-drive-linux" / "debug.log"


def setup_debug(enabled: bool = False, log_file: str | os.PathLike | None = None) -> Path | None:
    """启用或关闭调试模式，返回实际使用的日志文件路径。"""
    global _enabled, _log_path
    logger = logging.getLogger(LOGGER_NAME)
    setup_error: OSError | None = None
    path: Path | None = None
    with _lock:
        for handler in list(logger.handlers):
            logger.removeHandler(handler)
            try:
                handler.close()
            except Exception:
                pass
        _history.clear()
        _log_path = None
        _enabled = bool(enabled)
        if not _enabled:
            logger.setLevel(logging.CRITICAL + 1)
            logger.propagate = False
            logger.addHandler(logging.NullHandler())
            return None

        logger.setLevel(logging.DEBUG)
        logger.propagate = False
        formatter = logging.Formatter(_FORMAT, _DATE_FORMAT)
        handlers: list[logging.Handler] = [_MemoryHandler()]
        if sys.stderr is not None:
            handlers.append(logging.StreamHandler(sys.stderr))
        for handler in handlers:
            handler.setFormatter(formatter)

        try:
            default_path = not bool(log_file)
            path = Path(log_file).expanduser() if log_file else default_log_path()
            path.parent.mkdir(mode=0o700 if default_path else 0o755, parents=True, exist_ok=True)
            if default_path:
                try:
                    path.parent.chmod(0o700)
                except OSError:
                    pass
            file_handler = RotatingFileHandler(
                path, maxBytes=MAX_LOG_BYTES, backupCount=LOG_BACKUPS, encoding="utf-8"
            )
            file_handler.setFormatter(formatter)
            try:
                os.chmod(path, 0o600)
            except OSError:
                pass
            handlers.append(file_handler)
            _log_path = path
        except OSError as exc:
            setup_error = exc
            path = None

        for handler in handlers:
            logger.addHandler(handler)
        if setup_error is not None:
            logger.warning("无法创建调试日志文件，仅输出到终端和内存缓冲区：%s", setup_error)
    return path


def debug_enabled() -> bool:
    return _enabled


def debug_log_path() -> Path | None:
    return _log_path


def recent_logs() -> list[str]:
    with _lock:
        return list(_history)


def clear_logs() -> None:
    with _lock:
        _history.clear()
