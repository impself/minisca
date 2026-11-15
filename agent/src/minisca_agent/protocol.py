"""JSONL 协议读写。

标准输出只承载协议消息（每行一个 JSON 对象），日志走标准错误。
消息公共头：protocol_version、type、request_id，以及运行身份四元组。
"""

import json
import sys

from . import PROTOCOL_VERSION


class ProtocolError(Exception):
    """无效消息：字段缺失、版本不符、类型未知等，触发失败流程。"""


def read_message(line: str) -> dict:
    """解析一行 JSONL；空行跳过（返回 None）。"""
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


def write_message(message: dict) -> None:
    """把一条消息写到标准输出并立即刷新。"""
    envelope = {"protocol_version": PROTOCOL_VERSION, **message}
    sys.stdout.write(json.dumps(envelope, ensure_ascii=False) + "\n")
    sys.stdout.flush()


def reply(request: dict, type_: str, **fields) -> dict:
    """构造对某请求的应答：继承身份四元组与 request_id。"""
    response = {
        "type": type_,
        "request_id": request.get("request_id"),
    }
    for key in ("executor_id", "scan_id", "run_id", "snapshot_id"):
        if key in request:
            response[key] = request[key]
    response.update(fields)
    return response
