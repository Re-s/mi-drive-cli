"""本地设置持久化。"""
from __future__ import annotations

import json
import os
from dataclasses import asdict, dataclass, fields
from pathlib import Path


def default_config_dir() -> Path:
    base = os.environ.get("XDG_CONFIG_HOME") or os.path.join(Path.home(), ".config")
    return Path(base) / "mi-drive-linux"


def default_download_dir() -> str:
    # 优先使用 XDG 下载目录（中文环境通常为 ~/下载）
    config_home = Path(os.environ.get("XDG_CONFIG_HOME") or (Path.home() / ".config"))
    user_dirs = config_home / "user-dirs.dirs"
    try:
        for line in user_dirs.read_text(encoding="utf-8").splitlines():
            if line.startswith("XDG_DOWNLOAD_DIR="):
                raw = line.split("=", 1)[1].strip().strip('"')
                raw = raw.replace("$HOME", str(Path.home()))
                if raw:
                    return str(Path(raw) / "小米云盘")
    except OSError:
        pass
    return str(Path.home() / "Downloads" / "小米云盘")


@dataclass
class Settings:
    download_dir: str = ""
    theme: str = "system"  # system | light | dark
    notifications: bool = True

    def __post_init__(self):
        if not self.download_dir:
            self.download_dir = default_download_dir()

    @classmethod
    def load(cls, config_dir: Path) -> "Settings":
        path = Path(config_dir) / "settings.json"
        try:
            data = json.loads(path.read_text(encoding="utf-8"))
        except (OSError, ValueError):
            return cls()
        if not isinstance(data, dict):
            return cls()
        allowed = {f.name for f in fields(cls)}
        clean = {k: v for k, v in data.items() if k in allowed}
        if "theme" in clean and clean["theme"] not in ("system", "light", "dark"):
            clean["theme"] = "system"
        if "download_dir" in clean and not isinstance(clean["download_dir"], str):
            clean.pop("download_dir", None)
        if "notifications" in clean and not isinstance(clean["notifications"], bool):
            clean.pop("notifications", None)
        return cls(**clean)

    def save(self, config_dir: Path) -> None:
        path = Path(config_dir) / "settings.json"
        try:
            path.parent.mkdir(parents=True, exist_ok=True)
            tmp = path.with_name(path.name + ".tmp")
            tmp.write_text(json.dumps(asdict(self), ensure_ascii=False, indent=2), encoding="utf-8")
            os.replace(tmp, path)
        except OSError:
            pass
