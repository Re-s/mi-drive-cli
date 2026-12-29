"""数据模型。"""
from __future__ import annotations

from dataclasses import dataclass, field


def _to_int(value, default: int = 0) -> int:
    try:
        if value is None:
            return default
        return int(value)
    except (TypeError, ValueError):
        return default


def _to_id(value) -> str:
    if value is None:
        return ""
    return str(value)


@dataclass
class Item:
    id: str
    parent_id: str = "0"
    name: str = ""
    type: str = "other"
    size: int = 0
    sha1: str = ""
    label: str = ""
    create_time: int = 0
    modify_time: int = 0
    revision: str = ""
    raw: dict = field(default_factory=dict, repr=False)

    @property
    def is_folder(self) -> bool:
        return self.type == "folder"

    @property
    def extension(self) -> str:
        if "." in self.name and not self.is_folder:
            return self.name.rsplit(".", 1)[-1].lower()
        return (self.label or "").lower()

    @classmethod
    def from_api(cls, data: dict, fallback_parent: str = "0") -> "Item":
        data = data or {}
        name = str(data.get("name") or "")
        raw_type = str(data.get("type") or "").strip().lower()
        from .names import guess_type

        if raw_type in ("folder", "pic", "video", "audio", "doc", "other"):
            item_type = raw_type
        elif raw_type in ("dir", "directory") or data.get("isFolder") or data.get("folder") is True:
            item_type = "folder"
        else:
            item_type = guess_type(name, None)
        return cls(
            id=_to_id(data.get("id")),
            parent_id=_to_id(data.get("parentId") or data.get("parent_id") or fallback_parent) or fallback_parent,
            name=name,
            type=item_type,
            size=_to_int(data.get("size")),
            sha1=str(data.get("sha1") or ""),
            label=str(data.get("label") or ""),
            create_time=_to_int(data.get("createTime") or data.get("ctime")),
            modify_time=_to_int(data.get("modifyTime") or data.get("mtime") or data.get("createTime")),
            revision=_to_id(data.get("revision")),
            raw=data if isinstance(data, dict) else {},
        )


@dataclass
class Page:
    items: list[Item] = field(default_factory=list)
    has_more: bool = False
    cursor: str = ""
    total: int = 0
    raw: dict = field(default_factory=dict, repr=False)


@dataclass
class Quota:
    total: int = 0
    used: int = 0
    drive_used: int = 0
    gallery_used: int = 0

    @property
    def available(self) -> int:
        return max(0, self.total - self.used)

    @property
    def percent(self) -> float:
        if self.total <= 0:
            return 0.0
        return max(0.0, min(100.0, self.used * 100.0 / self.total))


@dataclass
class TrashItem:
    id: str
    name: str = ""
    size: int = 0
    type: str = "other"
    label: str = ""
    modify_time: int = 0
    raw: dict = field(default_factory=dict, repr=False)

    @property
    def is_folder(self) -> bool:
        return self.type == "folder"

    @property
    def extension(self) -> str:
        if "." in self.name and not self.is_folder:
            return self.name.rsplit(".", 1)[-1].lower()
        return (self.label or "").lower()

    @classmethod
    def from_api(cls, data: dict) -> "TrashItem":
        data = data or {}
        from .names import guess_type

        name = str(data.get("name") or "")
        raw_type = str(data.get("type") or "").lower()
        item_type = guess_type(name, raw_type if raw_type in ("folder", "pic", "video", "audio", "doc", "other") else None)
        return cls(
            id=_to_id(data.get("id")),
            name=name,
            size=_to_int(data.get("size")),
            type=item_type,
            label=str(data.get("label") or ""),
            modify_time=_to_int(data.get("modifyTime") or data.get("mtime") or data.get("deleteTime")),
            raw=data,
        )
