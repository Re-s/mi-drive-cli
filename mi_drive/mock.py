"""演示模式后端：完整模拟小米云盘接口，用于离线体验与界面测试。

演示数据只保存在内存中，不会连接小米服务器，也不会写入任何云端数据。
"""
from __future__ import annotations

import hashlib
import logging
import os
import shutil
import threading
import time
from pathlib import Path

from .errors import ApiError, CancelledError, StorageError
from .models import Item, Page, Quota, TrashItem
from .names import guess_type, sanitize_name, unique_path, validate_name

log = logging.getLogger(__name__)

GB = 1024**3
MB = 1024**2


class DemoClient:
    """与 MiDriveClient 同接口的内存模拟后端。"""

    is_demo = True

    def __init__(self):
        self._lock = threading.RLock()
        self._items: dict[str, Item] = {}
        self._trash: list[dict] = []  # {"item": TrashItem, "original_parent": str, "snapshot": dict[str, Item]}
        self._next_id = 1000
        self._base_total = 2048 * GB
        self._base_used = int(412.6 * GB)
        self._uploaded_delta = 0
        self._local_sources: dict[str, str] = {}
        self._build_demo_data()

    # ------------------------------------------------------------------ 数据构造
    def _id(self) -> str:
        self._next_id += 1
        return str(self._next_id)

    def _add(self, parent: str, name: str, type_: str, size: int = 0, age_hours: float = 0, sha1: str = "") -> Item:
        now = int(time.time() * 1000)
        ts = now - int(age_hours * 3600 * 1000)
        item = Item(
            id=self._id(),
            parent_id=parent,
            name=name,
            type="folder" if type_ == "folder" else guess_type(name, type_ if type_ in ("pic", "video", "audio", "doc", "other") else None),
            size=0 if type_ == "folder" else size,
            sha1=sha1 or (hashlib.sha1(f"demo:{name}:{size}".encode()).hexdigest() if type_ != "folder" else ""),
            create_time=ts,
            modify_time=ts - 3600_000 if type_ == "folder" else ts,
        )
        self._items[item.id] = item
        return item

    def _build_demo_data(self):
        docs = self._add("0", "工作文档", "folder", age_hours=120)
        self._add(docs.id, "2026 年度计划.docx", "doc", 2_480_000, 72)
        self._add(docs.id, "产品需求文档 v3.pdf", "doc", 8_642_112, 48)
        self._add(docs.id, "预算表_2026Q1.xlsx", "doc", 1_126_400, 26)
        self._add(docs.id, "会议纪要", "folder", age_hours=20)
        meeting = next(i for i in self._items.values() if i.name == "会议纪要")
        self._add(meeting.id, "0108 周会记录.md", "doc", 12_842, 18)
        self._add(meeting.id, "0122 复盘.txt", "doc", 6_291, 9)

        photos = self._add("0", "照片", "folder", age_hours=200)
        for idx, (name, size, age) in enumerate(
            [
                ("IMG_20260118_092143.jpg", 4_821_376, 60),
                ("IMG_20260118_092147.jpg", 5_126_144, 60),
                ("IMG_20260120_183522.jpg", 6_291_456, 40),
                ("IMG_20260214_201433.jpg", 7_120_896, 12),
                ("屏幕截图_2026-02-20.png", 1_842_688, 5),
            ]
        ):
            self._add(photos.id, name, "pic", size, age)
        self._add(photos.id, "旅行", "folder", age_hours=30)
        travel = next(i for i in self._items.values() if i.name == "旅行")
        self._add(travel.id, "西湖日落.jpg", "pic", 8_912_896, 25)
        self._add(travel.id, "灵隐寺.jpg", "pic", 7_354_368, 25)
        self._add(travel.id, "vlog 片段.mp4", "video", 268_435_456, 24)

        videos = self._add("0", "视频", "folder", age_hours=90)
        self._add(videos.id, "小米发布会精彩片段.mp4", "video", 1_181_116_416, 80)
        self._add(videos.id, "周末骑行记录.mov", "video", 842_006_528, 30)

        study = self._add("0", "学习资料", "folder", age_hours=300)
        self._add(study.id, "Linux 程序设计.pdf", "doc", 92_274_688, 280)
        self._add(study.id, "算法导论笔记.md", "doc", 184_320, 100)
        self._add(study.id, "英语听力 Unit 1.mp3", "audio", 24_641_536, 90)
        self._add(study.id, "英语听力 Unit 2.mp3", "audio", 26_214_400, 90)

        packages = self._add("0", "安装包", "folder", age_hours=500)
        self._add(packages.id, "deepin-desktop-25-amd64.iso", "other", 4_294_967_296, 450)
        self._add(packages.id, "VSCode-linux-x64.tar.gz", "other", 118_489_088, 400)
        self._add(packages.id, "字体合集.zip", "other", 356_515_840, 200)

        music = self._add("0", "音乐", "folder", age_hours=600)
        self._add(music.id, "夜曲.flac", "audio", 38_797_312, 520)
        self._add(music.id, "晴天.mp3", "audio", 9_437_184, 518)
        self._add(music.id, "稻香.mp3", "audio", 8_912_896, 517)

        self._add("0", "小米云盘使用说明.pdf", "doc", 2_457_600, 700)
        self._add("0", "2026 新年旅行清单.txt", "doc", 3_926, 160)
        self._add("0", "小米手机照片备份.zip", "other", 1_610_612_736, 5)

        # 回收站中的示例项目
        old = self._add("0", "旧版简历.docx", "doc", 245_760, 900)
        self._move_to_trash_locked(old.id, "0")
        old2 = self._add("0", "临时录屏.mp4", "video", 96_468_992, 500)
        self._move_to_trash_locked(old2.id, "0")
        old3 = self._add("0", "待整理", "folder", age_hours=800)
        self._add(old3.id, "照片备份 2025.zip", "other", 734_003_200, 800)
        self._move_to_trash_locked(old3.id, "0")

    # ------------------------------------------------------------------ 查询
    def _children(self, parent: str) -> list[Item]:
        return [i for i in self._items.values() if i.parent_id == parent]

    def _descendants(self, item_id: str) -> list[Item]:
        out = []
        for child in self._children(item_id):
            out.append(child)
            if child.is_folder:
                out.extend(self._descendants(child.id))
        return out

    def _require(self, item_id: str) -> Item:
        item = self._items.get(str(item_id))
        if item is None:
            raise ApiError("文件或目录不存在，可能已被删除或移动", 11002)
        return item

    def list_children(self, parent_id: str = "0", page: int = 1, limit: int = 100) -> Page:
        with self._lock:
            parent_id = str(parent_id)
            if parent_id != "0":
                parent = self._require(parent_id)
                if not parent.is_folder:
                    raise ApiError("目标不是目录", 11002)
            items = self._children(parent_id)
            items.sort(key=lambda i: (not i.is_folder, i.name.casefold()))
            page = max(1, int(page))
            limit = max(1, min(int(limit), 500))
            start = (page - 1) * limit
            chunk = items[start : start + limit]
            return Page(items=[_copy_item(i) for i in chunk], has_more=start + limit < len(items), total=len(items))

    def search(self, query: str, page: int = 1, limit: int = 100) -> Page:
        q = (query or "").strip().casefold()
        if not q:
            raise ApiError("搜索关键词不能为空")
        with self._lock:
            items = [i for i in self._items.values() if q in i.name.casefold()]
            items.sort(key=lambda i: (not i.is_folder, i.name.casefold()))
            page = max(1, int(page))
            limit = max(1, min(int(limit), 500))
            start = (page - 1) * limit
            chunk = items[start : start + limit]
            return Page(items=[_copy_item(i) for i in chunk], has_more=start + limit < len(items), total=len(items))

    def get_info(self, item_id: str) -> Item:
        with self._lock:
            if str(item_id) == "0":
                return Item(id="0", parent_id="0", name="/", type="folder")
            return _copy_item(self._require(item_id))

    def quota(self) -> Quota:
        with self._lock:
            drive_used = sum(i.size for i in self._items.values() if i.type != "folder") + self._uploaded_delta
            used = self._base_used + self._uploaded_delta
            return Quota(total=self._base_total, used=used, drive_used=drive_used, gallery_used=int(136.4 * GB))

    # ------------------------------------------------------------------ 创建 / 重命名
    def create_folder(self, name: str, parent_id: str = "0") -> Item:
        if not validate_name(name):
            raise ApiError("名称无效，请检查是否包含特殊字符或长度超限", 10002)
        with self._lock:
            parent_id = str(parent_id)
            self._require_folder(parent_id)
            for child in self._children(parent_id):
                if child.name.casefold() == name.casefold():
                    if child.is_folder:
                        return _copy_item(child)
                    raise ApiError("目标位置已有同名项目", 11005)
            now = int(time.time() * 1000)
            item = Item(id=self._id(), parent_id=parent_id, name=name, type="folder", create_time=now, modify_time=now)
            self._items[item.id] = item
            return _copy_item(item)

    def _require_folder(self, parent_id: str):
        if parent_id == "0":
            return
        parent = self._require(parent_id)
        if not parent.is_folder:
            raise ApiError("目标位置不是目录", 11002)

    def rename(self, item_id: str, new_name: str) -> dict:
        if not validate_name(new_name):
            raise ApiError("名称无效，请检查是否包含特殊字符或长度超限", 10002)
        with self._lock:
            item = self._require(item_id)
            for sibling in self._children(item.parent_id):
                if sibling.id != item.id and sibling.name.casefold() == new_name.casefold():
                    raise ApiError("目标位置已有同名项目", 11005)
            item.name = new_name
            item.modify_time = int(time.time() * 1000)
            return {"id": item.id, "name": new_name}

    # ------------------------------------------------------------------ 移动 / 复制 / 删除
    def _is_ancestor(self, ancestor_id: str, item_id: str) -> bool:
        current = self._items.get(item_id)
        while current is not None:
            if current.id == ancestor_id:
                return True
            current = self._items.get(current.parent_id)
        return False

    def _unique_name_locked(self, parent_id: str, name: str, exclude_id: str = "") -> str:
        existing = {c.name.casefold() for c in self._children(parent_id) if c.id != exclude_id}
        if name.casefold() not in existing:
            return name
        stem, dot, ext = name.rpartition(".")
        if not dot:
            stem, ext = name, ""
        i = 1
        while True:
            candidate = f"{stem} ({i}){'.' + ext if ext else ''}"
            if candidate.casefold() not in existing:
                return candidate
            i += 1

    def move(self, item_id: str, parent_id: str) -> dict:
        with self._lock:
            item = self._require(item_id)
            parent_id = str(parent_id)
            self._require_folder(parent_id)
            if item.is_folder and self._is_ancestor(item.id, parent_id):
                raise ApiError("不能将目录移动到自身或其子目录", 11010)
            if item.parent_id == parent_id:
                return {"sourceId": item.id, "operation": "MOVE", "status": "SUCCESS"}
            item.name = self._unique_name_locked(parent_id, item.name)
            item.parent_id = parent_id
            item.modify_time = int(time.time() * 1000)
            return {"sourceId": item.id, "operation": "MOVE", "status": "SUCCESS"}

    def copy(self, item_id: str, parent_id: str) -> dict:
        with self._lock:
            item = self._require(item_id)
            parent_id = str(parent_id)
            self._require_folder(parent_id)
            if item.parent_id == parent_id:
                raise ApiError("不能复制到原目录", 11003)
            if item.is_folder and self._is_ancestor(item.id, parent_id):
                raise ApiError("不能将目录复制到自身或其子目录", 11010)

            def clone(src: Item, dst_parent: str, is_root: bool) -> Item:
                now = int(time.time() * 1000)
                name = self._unique_name_locked(dst_parent, src.name)
                new = Item(
                    id=self._id(),
                    parent_id=dst_parent,
                    name=name,
                    type=src.type,
                    size=src.size,
                    sha1=src.sha1,
                    label=src.label,
                    create_time=now,
                    modify_time=now,
                )
                self._items[new.id] = new
                if src.id in self._local_sources:
                    self._local_sources[new.id] = self._local_sources[src.id]
                for child in self._children(src.id):
                    clone(child, new.id, False)
                return new

            clone(item, parent_id, True)
            return {"sourceId": item.id, "operation": "COPY", "status": "SUCCESS"}

    def _move_to_trash_locked(self, item_id: str, original_parent: str):
        item = self._require(item_id)
        snapshot = {item.id: _copy_item(item)}
        for d in self._descendants(item.id):
            snapshot[d.id] = _copy_item(d)
        trash_item = TrashItem(
            id=item.id,
            name=item.name,
            size=sum(x.size for x in snapshot.values() if not x.is_folder),
            type=item.type,
            label=item.label,
            modify_time=int(time.time() * 1000),
        )
        self._trash.insert(0, {"item": trash_item, "original_parent": original_parent, "snapshot": snapshot})
        for sid in snapshot:
            self._items.pop(sid, None)

    def _remove_subtree_locked(self, item_id: str):
        for d in self._descendants(item_id):
            self._items.pop(d.id, None)
            self._local_sources.pop(d.id, None)
        self._items.pop(item_id, None)
        self._local_sources.pop(item_id, None)

    def trash(self, item_id: str) -> dict:
        with self._lock:
            item = self._require(item_id)
            if item.id == "0":
                raise ApiError("此操作不适用于根目录")
            self._move_to_trash_locked(item.id, item.parent_id)
            return {"sourceId": item.id, "operation": "DELETE", "status": "SUCCESS"}

    def list_trash(self, cursor: str = "") -> Page:
        with self._lock:
            try:
                start = max(0, int(cursor)) if cursor else 0
            except ValueError:
                start = 0
            limit = 50
            chunk = self._trash[start : start + limit]
            next_cursor = str(start + limit) if start + limit < len(self._trash) else ""
            return Page(
                items=[_copy_trash(entry["item"]) for entry in chunk],
                has_more=bool(next_cursor),
                cursor=next_cursor,
                total=len(self._trash),
            )

    def _find_trash(self, item_id: str) -> dict:
        for entry in self._trash:
            if entry["item"].id == str(item_id):
                return entry
        raise ApiError("回收站中未找到该项目", 11002)

    def restore(self, item_id: str) -> dict:
        with self._lock:
            entry = self._find_trash(item_id)
            self._trash.remove(entry)
            original_parent = entry["original_parent"]
            if original_parent != "0" and original_parent not in self._items:
                original_parent = "0"
            snapshot: dict[str, Item] = entry["snapshot"]
            root = snapshot[entry["item"].id]
            root.parent_id = original_parent
            root.name = self._unique_name_locked(original_parent, root.name)
            now = int(time.time() * 1000)
            for item in snapshot.values():
                item.modify_time = now
                self._items[item.id] = item
            return {"id": str(item_id), "status": "SUCCESS"}

    def purge(self, item_id: str) -> dict:
        with self._lock:
            entry = self._find_trash(item_id)
            self._trash.remove(entry)
            return {"id": str(item_id), "status": "SUCCESS"}

    # ------------------------------------------------------------------ 上传
    def upload(self, local_path, parent_id: str = "0", name: str | None = None, on_progress=None, cancel_event=None) -> Item:
        src = Path(local_path)
        if not src.is_file():
            raise StorageError("上传源不是有效的本地文件")
        file_name = sanitize_name(name if name is not None else src.name)
        size = src.stat().st_size
        if size <= 0:
            raise StorageError("小米云盘不支持上传空文件（0 字节）")
        log.info("演示上传开始 file=%r size=%d parent_id=%s", file_name, size, parent_id)
        # 模拟校验值计算
        digest = hashlib.sha1()
        read = 0
        # 大文件仍模拟进度，但不让演示模式的延迟随文件大小无限增长。
        hash_delay = min(0.005, 1.0 / max(1, size // MB))
        with open(src, "rb") as f:
            while True:
                if cancel_event is not None and cancel_event.is_set():
                    raise CancelledError()
                chunk = f.read(1024 * 1024)
                if not chunk:
                    break
                digest.update(chunk)
                read += len(chunk)
                if on_progress:
                    on_progress(min(read, size), size, "hash")
                time.sleep(hash_delay)
        if on_progress:
            on_progress(size, size, "hash")
        steps = 18
        uploaded = 0
        for i in range(1, steps + 1):
            if cancel_event is not None and cancel_event.is_set():
                raise CancelledError()
            time.sleep(0.035)
            uploaded = size * i // steps
            if on_progress:
                on_progress(uploaded, size, "upload")
        with self._lock:
            self._require_folder(str(parent_id))
            final_name = self._unique_name_locked(str(parent_id), file_name)
            now = int(time.time() * 1000)
            item = Item(
                id=self._id(),
                parent_id=str(parent_id),
                name=final_name,
                type=guess_type(final_name, None),
                size=size,
                sha1=digest.hexdigest(),
                create_time=now,
                modify_time=now,
            )
            self._items[item.id] = item
            self._local_sources[item.id] = str(src)
            self._uploaded_delta += size
            log.info("演示上传完成 file=%r size=%d file_id=%s", final_name, size, item.id)
            return _copy_item(item)

    # ------------------------------------------------------------------ 下载
    def download(self, file_id: str, dest_path, on_progress=None, cancel_event=None) -> Item:
        with self._lock:
            item = self._require(file_id)
            if item.is_folder:
                raise ApiError("文件夹不能直接下载")
            item = _copy_item(item)
            local_source = self._local_sources.get(item.id)
        log.info("演示下载开始 file=%r size=%d file_id=%s", item.name, item.size, item.id)
        dest = Path(dest_path)
        dest.parent.mkdir(parents=True, exist_ok=True)
        tmp = dest.with_name(dest.name + ".demo.part")
        size = max(1, item.size)
        steps = 20
        try:
            with open(tmp, "wb") as out:
                if local_source and os.path.isfile(local_source):
                    copied = 0
                    copy_delay = min(0.02, 1.0 / max(1, size // (512 * 1024)))
                    with open(local_source, "rb") as srcf:
                        while True:
                            if cancel_event is not None and cancel_event.is_set():
                                raise CancelledError()
                            chunk = srcf.read(512 * 1024)
                            if not chunk:
                                break
                            out.write(chunk)
                            copied += len(chunk)
                            if on_progress:
                                on_progress(min(copied, size), size)
                            time.sleep(copy_delay)
                else:
                    header = (
                        "这是小米云盘 Linux 客户端「演示模式」生成的示例文件，并非真实云端内容。\n"
                        f"文件名：{item.name}\n大小：{item.size} 字节\n"
                    ).encode("utf-8")
                    out.write(header[:size])
                    done = min(len(header), size)
                    for i in range(1, steps + 1):
                        if cancel_event is not None and cancel_event.is_set():
                            raise CancelledError()
                        done = size * i // steps
                        if on_progress:
                            on_progress(done, size)
                        time.sleep(0.04)
                    out.truncate(size)
                out.flush()
            if cancel_event is not None and cancel_event.is_set():
                raise CancelledError()
            os.replace(tmp, dest)
            log.info("演示下载完成 file=%r size=%d file_id=%s", item.name, item.size, item.id)
            if on_progress:
                on_progress(size, size)
            return item
        except BaseException:
            try:
                tmp.unlink()
            except OSError:
                pass
            raise


def _copy_item(item: Item) -> Item:
    return Item(
        id=item.id,
        parent_id=item.parent_id,
        name=item.name,
        type=item.type,
        size=item.size,
        sha1=item.sha1,
        label=item.label,
        create_time=item.create_time,
        modify_time=item.modify_time,
        revision=item.revision,
    )


def _copy_trash(item: TrashItem) -> TrashItem:
    return TrashItem(
        id=item.id,
        name=item.name,
        size=item.size,
        type=item.type,
        label=item.label,
        modify_time=item.modify_time,
    )
