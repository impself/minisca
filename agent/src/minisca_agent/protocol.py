"""JSONL 协议读写（双向）。

Agent 是协议的发起方之一：调查循环主动发出 tool.request / model.request
并等待 Go 的应答；Go 也会下发 start / cancel 等控制消息。标准输出只承载
协议消息，日志走标准错误。消息公共头：protocol_version、type、request_id。
"""

import json
import sys
import threading
import uuid

from . import PROTOCOL_VERSION


class ProtocolError(Exception):
    """无效消息：字段缺失、版本不符、类型未知等。"""


class Channel:
    """管理 stdin/stdout 的双向消息流。

    后台线程持续读取标准输入：应答（与已发请求同 request_id）交付给
    等待方；下发消息交给 on_message 回调。
    """

    def __init__(self, on_message) -> None:
        self._on_message = on_message
        self._identity: dict[str, str] = {}
        self._pending: dict[str, QueueSlot] = {}
        self._lock = threading.Lock()
        self._write_lock = threading.Lock()
        self._closed = False

    def bind_identity(self, start_message: dict) -> None:
        self._identity = {
            key: start_message[key]
            for key in ("executor_id", "scan_id", "run_id", "snapshot_id")
            if key in start_message
        }

    def call(self, type_: str, timeout: float | None = 60.0, **fields) -> dict:
        """发出一条请求并等待同 request_id 的应答；timeout 为 None 表示不设超时。"""
        request_id = uuid.uuid4().hex
        slot = QueueSlot()
        with self._lock:
            if self._closed:
                raise ProtocolError("channel closed")
            self._pending[request_id] = slot
        message = {**fields, **self._identity, "protocol_version": PROTOCOL_VERSION,
                   "type": type_, "request_id": request_id}
        self._write(message)
        response = slot.wait(timeout)
        with self._lock:
            self._pending.pop(request_id, None)
            closed = self._closed
        if response is None:
            if closed:
                raise ProtocolError("channel closed")
            raise ProtocolError(f"{type_} timeout after {timeout}s")
        if response.get("type", "").endswith(".error") or response.get("type") == "error":
            raise ProtocolError(str(response.get("message") or response.get("error") or "request failed"))
        return response

    def _write(self, message: dict) -> None:
        envelope = {"protocol_version": PROTOCOL_VERSION, **message}
        try:
            line = json.dumps(envelope, ensure_ascii=False, allow_nan=False) + "\n"
        except (TypeError, ValueError) as exc:
            raise ProtocolError(f"unserializable protocol message: {exc}") from exc
        if len(line.encode("utf-8")) > MAX_MESSAGE_BYTES:
            raise ProtocolError("outbound message_too_large")
        with self._write_lock:
            sys.stdout.write(line)
            sys.stdout.flush()

    def reply(self, request: dict, type_: str, **fields) -> None:
        """对 Go 下发的消息回一条应答（沿用其 request_id 与身份）。"""
        response = {"type": type_, "request_id": request.get("request_id")}
        for key in ("executor_id", "scan_id", "run_id", "snapshot_id"):
            if key in request:
                response[key] = request[key]
        response.update(fields)
        self._write(response)

    def serve(self) -> None:
        """阻塞读取标准输入直到关闭；每行分派给应答表或回调。"""
        try:
            for line in sys.stdin:
                try:
                    message = read_message(line)
                except ProtocolError as exc:
                    # 协议违规（含超限）回写错误后终止本进程：失败流程必须
                    # 结束，不能带着降级状态继续调查。
                    self._write({"type": "error", "code": "protocol_error", "message": str(exc)})
                    raise
                if message is None:
                    continue
                request_id = message.get("request_id")
                with self._lock:
                    slot = self._pending.pop(request_id, None) if request_id else None
                if slot is not None:
                    slot.deliver(message)
                else:
                    self._on_message(message)
        finally:
            with self._lock:
                self._closed = True
                pending = list(self._pending.values())
                self._pending.clear()
            for slot in pending:
                slot.cancel()


MAX_MESSAGE_BYTES = 4 << 20  # 单条协议消息上限（UTF-8 字节，与 Go 端一致）


def read_message(line: str) -> dict | None:
    """解析一行 JSONL；空行返回 None。超 4 MiB 直接拒绝。"""
    # 字节上限检查必须先于 strip：前导空白会使合法 JSON 绕过限制。
    if len(line.encode("utf-8")) > MAX_MESSAGE_BYTES:
        raise ProtocolError("message_too_large")
    line = line.strip()
    if not line:
        return None
    try:
        message = json.loads(line)
    except json.JSONDecodeError as exc:
        raise ProtocolError(f"invalid json: {exc}") from exc
    if not isinstance(message, dict):
        raise ProtocolError("message must be a json object")
    if message.get("protocol_version") != PROTOCOL_VERSION:
        raise ProtocolError(
            f"protocol_version mismatch: want {PROTOCOL_VERSION}, "
            f"got {message.get('protocol_version')!r}"
        )
    if not isinstance(message.get("type"), str) or not message["type"]:
        raise ProtocolError("missing message type")
    return message


class QueueSlot:
    """一次请求的等待槽；wait/deliver 跨线程交接。"""

    def __init__(self) -> None:
        self._event = threading.Event()
        self._response: dict | None = None

    def deliver(self, response: dict) -> None:
        self._response = response
        self._event.set()

    def cancel(self) -> None:
        self._event.set()

    def wait(self, timeout: float | None) -> dict | None:
        self._event.wait(timeout)
        return self._response


def log(text: str) -> None:
    """诊断日志走标准错误，不进入协议流。"""
    sys.stderr.write(text + "\n")
    sys.stderr.flush()
