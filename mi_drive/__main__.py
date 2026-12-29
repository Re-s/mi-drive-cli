from __future__ import annotations

import os

from .cli import build_parser, run as run_cli
from .debug import setup_debug

__all__ = ["build_parser", "main"]


def _env_flag(name: str) -> bool:
    return os.environ.get(name, "").strip().lower() in {"1", "true", "yes", "on", "debug"}


def _debug_settings(args) -> tuple[bool, str | None]:
    log_file = args.log_file or os.environ.get("MI_DRIVE_LOG_FILE") or None
    debug = bool(args.debug or log_file or _env_flag("MI_DRIVE_DEBUG"))
    return debug, log_file


def main(argv: list[str] | None = None) -> int:
    args = build_parser().parse_args(argv)
    debug, log_file = _debug_settings(args)
    command = getattr(args, "command", None)
    if command in (None, "gui"):
        # 不指定子命令时保持原有行为：启动 GTK 图形界面。
        # 延迟导入图形界面，让 --help / --version 在无显示环境下也能工作。
        from .gui import run

        return run(args.demo, debug=debug, log_file=log_file)
    setup_debug(debug, log_file)
    try:
        return run_cli(args)
    finally:
        setup_debug(False)


if __name__ == "__main__":
    raise SystemExit(main())
