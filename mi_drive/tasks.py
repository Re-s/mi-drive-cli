"""后台上传/下载任务队列。

- 上传、下载各 2 个并发工作线程；
- 任务进度通过回调通知界面（由界面层调度回主线程）；
- 支持取消、失败重试、清理已完成任务；
- 文件夹下载在单个任务内递归完成；文件夹上传先建立远端目录，再批量加入文件任务。
"""
from __future__ import annotations

import logging
import os
import queue
import threading
import time
import uuid
from dataclasses import dataclass, field
from pathlib import Path
from typing import Callable

from .errors import CancelledError, MiDriveError, StorageError
from .models import Item
from .names import format_size, sanitize_name, unique_path

QUEUED = "queued"
RUNNING = "running"
DONE = "done"
FAILED = "failed"
CANCELLED = "cancelled"
FINISHED_STATES = (DONE, FAILED, CANCELLED)

log = logging.getLogger(__name__)


@dataclass
class Task:
    id: str
    kind: str  # upload | download
    name: str
    state: str = QUEUED
    detail: str = "等待中"
    done: int = 0
    total: int = 0
    speed: float = 0.0
    error: str = ""
    created_at: float = field(default_factory=time.time)
    started_at: float = 0.0
    finished_at: float = 0.0
    upload_name: str | None = None
    local_path: str = ""
    parent_id: str = "0"
    dest_dir: str = ""
    item: Item | None = None
    result: Item | None = None
    result_path: str = ""
    is_folder: bool = False
    cancel_event: threading.Event = field(default_factory=threading.Event, repr=False)
    _last_emit: float = 0.0
    _last_raw_done: int = 0
    _last_raw_time: float = 0.0
    _raw_speed: float = 0.0

    @property
    def progress(self) -> float:
        if self.state == DONE:
            return 1.0
        if self.total <= 0:
            return 0.0
        return max(0.0, min(1.0, self.done / self.total))

    @property
    def percent(self) -> int:
        return int(round(self.progress * 100))

    @property
    def active(self) -> bool:
        return self.state in (QUEUED, RUNNING)

    @property
    def display_detail(self) -> str:
        if self.state == QUEUED:
            return "等待中"
        if self.state == RUNNING:
            if self.kind == "upload":
                return self.detail or "正在上传…"
            return self.detail or "正在下载…"
        if self.kind == "upload":
            return "上传完成" if self.state == DONE else self.detail
        return "下载完成" if self.state == DONE else self.detail


class TransferManager:
    def __init__(
        self,
        client,
        *,
        on_change: Callable[[], None] | None = None,
        on_finished: Callable[[Task], None] | None = None,
        notify: Callable[[str, str], None] | None = None,
        max_uploads: int = 2,
        max_downloads: int = 2,
    ):
        self.client = client
        self.on_change = on_change
        self.on_finished = on_finished
        self.notify = notify or (lambda message, level="info": None)
        self._lock = threading.RLock()
        self._tasks: dict[str, Task] = {}
        self._order: list[str] = []
        self._upload_queue: queue.Queue[str | None] = queue.Queue()
        self._download_queue: queue.Queue[str | None] = queue.Queue()
        self._stop = threading.Event()
        self._last_change_emit = 0.0
        self._threads: list[threading.Thread] = []
        for i in range(max(1, max_uploads)):
            t = threading.Thread(target=self._worker, args=("upload",), name=f"mi-upload-{i}", daemon=True)
            t.start()
            self._threads.append(t)
        for i in range(max(1, max_downloads)):
            t = threading.Thread(target=self._worker, args=("download",), name=f"mi-download-{i}", daemon=True)
            t.start()
            self._threads.append(t)
        log.debug(
            "传输管理器已启动 upload_workers=%d download_workers=%d",
            max(1, max_uploads),
            max(1, max_downloads),
        )

    # ------------------------------------------------------------------ 任务访问
    def tasks(self) -> list[Task]:
        with self._lock:
            return [self._tasks[i] for i in self._order if i in self._tasks]

    def get(self, task_id: str) -> Task | None:
        with self._lock:
            return self._tasks.get(task_id)

    def counts(self) -> dict[str, int]:
        with self._lock:
            tasks = [self._tasks[i] for i in self._order if i in self._tasks]
        active_up = sum(1 for t in tasks if t.kind == "upload" and t.active)
        active_down = sum(1 for t in tasks if t.kind == "download" and t.active)
        return {"upload": active_up, "download": active_down, "active": active_up + active_down, "total": len(tasks)}

    # ------------------------------------------------------------------ 事件
    def _emit(self, force: bool = False) -> None:
        if self.on_change is None:
            return
        now = time.monotonic()
        if not force and now - self._last_change_emit < 0.07:
            return
        self._last_change_emit = now
        try:
            self.on_change()
        except Exception:
            pass

    def _finished(self, task: Task) -> None:
        try:
            self.on_finished(task)
        except Exception:
            pass

    # ------------------------------------------------------------------ 入队
    def _create(self, **kwargs) -> Task:
        task = Task(id=uuid.uuid4().hex[:12], created_at=time.time(), **kwargs)
        with self._lock:
            self._tasks[task.id] = task
            self._order.append(task.id)
        return task

    def enqueue_upload(self, local_path: str, parent_id: str = "0", name: str | None = None) -> Task:
        p = Path(local_path).expanduser()
        try:
            size = p.stat().st_size
        except OSError:
            size = 0
        task = self._create(
            kind="upload",
            name=p.name,
            local_path=str(p),
            parent_id=str(parent_id),
            upload_name=name,
            total=size,
            detail="等待上传",
        )
        self._upload_queue.put(task.id)
        self._emit(force=True)
        log.debug("上传任务入队 id=%s name=%r size=%d", task.id, task.name, size)
        return task

    def enqueue_upload_folder(self, local_dir: str, parent_id: str = "0") -> None:
        log.debug("准备上传文件夹 name=%r parent_id=%s", Path(local_dir).name, parent_id)
        thread = threading.Thread(
            target=self._prepare_folder_upload,
            args=(str(Path(local_dir).expanduser()), str(parent_id)),
            daemon=True,
            name="mi-folder-scan",
        )
        thread.start()

    def _prepare_folder_upload(self, local_dir: str, parent_id: str) -> None:
        root = Path(local_dir)
        if not root.is_dir():
            self.notify("选择的文件夹不存在或无法读取", "error")
            return
        try:
            root_name = sanitize_name(root.name, "新建文件夹")
            remote_root = self.client.create_folder(root_name, parent_id).id
            folder_map: dict[str, str] = {"": remote_root}
            count = 0
            errors = 0
            for current, dirs, files in os.walk(root, topdown=True, followlinks=False):
                dirs[:] = sorted(d for d in dirs if not os.path.islink(os.path.join(current, d)))
                files.sort()
                rel = os.path.relpath(current, root)
                rel = "" if rel == "." else rel
                remote_parent = folder_map.get(rel)
                if remote_parent is None:
                    # 父目录创建失败，跳过该分支
                    errors += 1
                    continue
                for d in dirs:
                    child_rel = os.path.join(rel, d) if rel else d
                    child_remote = self.client.create_folder(sanitize_name(d, "新建文件夹"), remote_parent).id
                    folder_map[child_rel] = child_remote
                for fname in files:
                    fpath = os.path.join(current, fname)
                    if not os.path.isfile(fpath) or os.path.islink(fpath):
                        continue
                    try:
                        self.enqueue_upload(fpath, folder_map[rel])
                        count += 1
                    except Exception:
                        errors += 1
            self.notify(f"已添加文件夹「{root_name}」：{count} 个文件" + (f"，{errors} 项跳过" if errors else ""), "info")
        except CancelledError:
            return
        except Exception as e:
            message = e.message if isinstance(e, MiDriveError) else str(e)
            self.notify(f"上传文件夹失败：{message}", "error")

    def enqueue_download(self, item: Item, dest_dir: str) -> Task:
        task = self._create(
            kind="download",
            name=item.name,
            item=item,
            dest_dir=str(Path(dest_dir).expanduser()),
            total=item.size,
            detail="等待下载",
            is_folder=item.is_folder,
        )
        self._download_queue.put(task.id)
        self._emit(force=True)
        log.debug(
            "下载任务入队 id=%s name=%r size=%d folder=%s",
            task.id,
            task.name,
            task.total,
            item.is_folder,
        )
        return task

    def cancel(self, task_id: str) -> None:
        task = self.get(task_id)
        if task is None or not task.active:
            return
        log.info("请求取消任务 id=%s kind=%s name=%r state=%s", task.id, task.kind, task.name, task.state)
        task.cancel_event.set()
        if task.state == QUEUED:
            with self._lock:
                task.state = CANCELLED
                task.finished_at = time.time()
                task.detail = "已取消"
            log.info("任务已取消 id=%s kind=%s name=%r", task.id, task.kind, task.name)
            self._emit(force=True)
            self._finished(task)
        else:
            task.detail = "正在取消…"
            self._emit(force=True)

    def retry(self, task_id: str) -> Task | None:
        old = self.get(task_id)
        if old is None or old.active:
            return None
        log.info("重试任务 id=%s kind=%s name=%r", old.id, old.kind, old.name)
        if old.kind == "upload":
            return self.enqueue_upload(old.local_path, old.parent_id, old.upload_name)
        if old.item is not None:
            return self.enqueue_download(old.item, old.dest_dir)
        return None

    def clear_finished(self) -> int:
        with self._lock:
            removed = 0
            for tid in list(self._order):
                t = self._tasks.get(tid)
                if t is not None and t.state in FINISHED_STATES:
                    del self._tasks[tid]
                    self._order.remove(tid)
                    removed += 1
        if removed:
            log.debug("清理已结束任务 count=%d", removed)
            self._emit(force=True)
        return removed

    def shutdown(self) -> None:
        log.debug("关闭传输管理器")
        self._stop.set()
        with self._lock:
            for t in self._tasks.values():
                if t.active:
                    t.cancel_event.set()
        for _ in self._threads:
            if _.name.startswith("mi-upload"):
                self._upload_queue.put(None)
            else:
                self._download_queue.put(None)
        for t in self._threads:
            t.join(timeout=0.8)

    # ------------------------------------------------------------------ 上传工作线程
    def _worker(self, kind: str) -> None:
        q = self._upload_queue if kind == "upload" else self._download_queue
        while not self._stop.is_set():
            try:
                task_id = q.get(timeout=0.5)
            except queue.Empty:
                continue
            if task_id is None:
                break
            try:
                task = self.get(task_id)
                if task is None or task.state != QUEUED:
                    continue
                if self._stop.is_set():
                    continue
                task.state = RUNNING
                task.started_at = time.time()
                task.detail = "准备中…"
                task._last_raw_time = time.monotonic()
                log.info(
                    "任务开始 id=%s kind=%s name=%r total=%d worker=%s",
                    task.id,
                    task.kind,
                    task.name,
                    task.total,
                    threading.current_thread().name,
                )
                self._emit(force=True)
                self._run_task(task)
            finally:
                try:
                    q.task_done()
                except ValueError:
                    pass

    def _run_task(self, task: Task) -> None:
        try:
            if task.kind == "upload":
                result = self.client.upload(
                    task.local_path,
                    task.parent_id,
                    task.upload_name,
                    on_progress=lambda done, total, phase, t=task: self._upload_progress(t, done, total, phase),
                    cancel_event=task.cancel_event,
                )
                task.result = result
                task.result_path = task.local_path
            else:
                self._run_download(task)
            if task.cancel_event.is_set():
                raise CancelledError()
            with self._lock:
                task.state = DONE
                task.done = task.total or task.done
                task.finished_at = time.time()
                task.speed = 0.0
                task.detail = "上传完成" if task.kind == "upload" else "下载完成"
            log.info(
                "任务完成 id=%s kind=%s name=%r done=%d total=%d elapsed=%.1fs",
                task.id,
                task.kind,
                task.name,
                task.done,
                task.total,
                task.finished_at - task.started_at,
            )
            self._emit(force=True)
            self._finished(task)
        except CancelledError:
            with self._lock:
                task.state = CANCELLED
                task.finished_at = time.time()
                task.speed = 0.0
                task.detail = "已取消"
            log.info("任务取消 id=%s kind=%s name=%r", task.id, task.kind, task.name)
            self._emit(force=True)
            self._finished(task)
        except MiDriveError as e:
            with self._lock:
                task.state = FAILED
                task.finished_at = time.time()
                task.speed = 0.0
                task.error = e.message
                task.detail = e.message
            log.warning("任务失败 id=%s kind=%s name=%r error=%s", task.id, task.kind, task.name, e.message)
            self._emit(force=True)
            self._finished(task)
        except OSError as e:
            message = e.strerror or str(e)
            with self._lock:
                task.state = FAILED
                task.finished_at = time.time()
                task.speed = 0.0
                task.error = f"本地文件读写失败：{message}"
                task.detail = task.error
            log.warning(
                "任务本地文件错误 id=%s kind=%s name=%r error=%s",
                task.id,
                task.kind,
                task.name,
                message,
            )
            self._emit(force=True)
            self._finished(task)
        except Exception as e:  # 兜底，避免工作线程退出
            with self._lock:
                task.state = FAILED
                task.finished_at = time.time()
                task.speed = 0.0
                task.error = f"发生未知错误：{e}"
                task.detail = task.error
            log.exception("任务发生未预期异常 id=%s kind=%s name=%r", task.id, task.kind, task.name)
            self._emit(force=True)
            self._finished(task)

    def _upload_progress(self, task: Task, done: int, total: int, phase: str) -> None:
        total = max(1, int(total))
        done = max(0, min(int(done), total))
        with self._lock:
            if task.cancel_event.is_set():
                return
            task.total = total
            if phase == "hash":
                frac = done / total
                task.done = int(total * 0.08 * frac)
                task.detail = "正在计算校验值…" if frac < 1 else "正在创建云端任务…"
                task.speed = 0.0
            else:
                frac = done / total
                task.done = int(total * (0.08 + 0.92 * frac))
                task.detail = f"正在上传 {int(frac * 100)}%"
                now = time.monotonic()
                dt = now - (task._last_raw_time or now)
                if dt >= 0.2 and done >= task._last_raw_done:
                    inst = (done - task._last_raw_done) / dt
                    task._raw_speed = inst if task._raw_speed <= 0 else task._raw_speed * 0.55 + inst * 0.45
                    task._last_raw_done = done
                    task._last_raw_time = now
                    task.speed = task._raw_speed
        self._emit()

    # ------------------------------------------------------------------ 下载
    def _walk_remote_files(self, folder: Item, prefix: tuple[str, ...] = ()):
        """递归列出文件夹内所有文件，产出 (Item, 相对路径各段)。"""
        page = 1
        while True:
            result = self.client.list_children(folder.id, page=page, limit=500)
            for child in result.items:
                if child.is_folder:
                    yield from self._walk_remote_files(child, prefix + (child.name,))
                else:
                    yield child, prefix
            if not result.has_more or not result.items:
                break
            page += 1

    def _download_progress(self, task: Task, base_done: int, total_all: int, cur_total: int, cur_done: int, label: str | None = None) -> None:
        with self._lock:
            if task.cancel_event.is_set():
                task.detail = "正在取消…"
                self._emit(force=True)
                return
            cur_total = max(1, int(cur_total))
            cur_done = max(0, min(int(cur_done), cur_total))
            before = task.done
            task.total = max(1, total_all)
            task.done = min(task.total, base_done + cur_done)
            if label:
                task.detail = label if len(label) <= 42 else "…" + label[-41:]
            now = time.monotonic()
            dt = now - (task._last_raw_time or now)
            if dt >= 0.2:
                inst = max(0, task.done - before) / dt
                task._raw_speed = inst if task._raw_speed <= 0 else task._raw_speed * 0.55 + inst * 0.45
                task._last_raw_time = now
                task.speed = task._raw_speed
        self._emit()

    def _run_download(self, task: Task) -> None:
        item = task.item
        if item is None:
            raise StorageError("下载任务缺少文件信息")
        dest_dir = Path(task.dest_dir)
        dest_dir.mkdir(parents=True, exist_ok=True)
        if item.is_folder:
            with self._lock:
                task.detail = "正在统计文件夹内容…"
            self._emit(force=True)
            entries: list[tuple[Item, tuple[str, ...]]] = []
            for child, prefix in self._walk_remote_files(item):
                if task.cancel_event.is_set():
                    raise CancelledError()
                entries.append((child, prefix))
            total_all = max(1, sum(max(0, c.size) for c, _ in entries))
            with self._lock:
                task.total = total_all
                task.done = 0
                task.detail = f"共 {len(entries)} 个文件"
            self._emit(force=True)
            root_name = sanitize_name(item.name, "未命名文件夹")
            local_root = unique_path(dest_dir, root_name)
            local_root.mkdir(parents=True, exist_ok=True)
            task.result_path = str(local_root)
            base_done = 0
            try:
                for child, prefix in entries:
                    if task.cancel_event.is_set():
                        raise CancelledError()
                    local_parent = local_root.joinpath(*[sanitize_name(p, "未命名") for p in prefix])
                    local_parent.mkdir(parents=True, exist_ok=True)
                    target = unique_path(local_parent, child.name)
                    rel_label = "/".join((item.name, *prefix, child.name))

                    def cb(done: int, total: int, b=base_done, c=child, label=rel_label):
                        self._download_progress(task, b, total_all, total, done, label)

                    self.client.download(child.id, target, on_progress=cb, cancel_event=task.cancel_event)
                    base_done += max(0, child.size)
            except CancelledError:
                raise
            except MiDriveError as e:
                raise StorageError(f"文件夹下载中断：{e.message}（已下载的文件保留在本地）") from None
            if not entries:
                # 空文件夹：仅创建本地目录
                task.detail = "空文件夹，已创建本地目录"
            self._emit(force=True)
        else:
            target = unique_path(dest_dir, item.name)
            task.result_path = str(target)
            with self._lock:
                task.total = max(1, item.size)
                task.done = 0
                task.detail = f"正在下载 {item.name}" if len(item.name) <= 36 else "正在下载…"
            self._emit(force=True)

            def cb(done: int, total: int):
                self._download_progress(task, 0, max(1, item.size or total), total, done, None)

            result = self.client.download(item.id, target, on_progress=cb, cancel_event=task.cancel_event)
            task.result = result
            with self._lock:
                task.dest_dir = str(dest_dir)
