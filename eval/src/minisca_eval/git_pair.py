import json
import secrets
from datetime import datetime
from pathlib import Path

from .business_review import blind_report


def write_git_pair(incremental: Path, full: Path, out: Path) -> None:
    if out.exists():
        raise ValueError("匿名评审材料须保存到新目录")
    exports = {group: json.loads(path.read_text(encoding="utf-8")) for group, path in (
        ("incremental", incremental), ("full", full),
    )}
    first, second = (doc["run"] for doc in exports.values())
    if first["id"] == second["id"] or not first["snapshot_digest"] or first["snapshot_digest"] != second["snapshot_digest"]:
        raise ValueError("两份报告必须来自同一源码快照的不同运行")
    if first["model"] != second["model"] or first.get("business_context") or second.get("business_context"):
        raise ValueError("两份技术审查报告必须使用同一模型")
    for field in ("max_calls", "max_tokens", "skill_version_ids"):
        if first.get(field) != second.get(field):
            raise ValueError(f"两组的 {field} 不一致")

    profiles = set()
    metrics = {}
    for group, doc in exports.items():
        run = doc["run"]
        if run["status"] != "completed" or run["report"]["stop_reason"] != "model_concluded":
            raise ValueError(f"{group} 组未形成模型结论")
        completed = [call for call in doc["model_calls"] if call["status"] == "completed"]
        if not any(call["purpose"] == "investigate" for call in completed):
            raise ValueError(f"{group} 组没有已完成的模型调查调用")
        planned_with_model = any(call["purpose"] == "plan" for call in completed)
        if planned_with_model != (group == "full"):
            raise ValueError(f"{group} 组的模型调用与该组规划方式不一致")
        profiles.update((call["model_name"], call.get("model_profile_id")) for call in completed)
        tokens_known = [call for call in completed if type(call.get("prompt_tokens")) is int and type(call.get("completion_tokens")) is int]
        metrics[group] = {
            "run_id": run["id"],
            "review_seconds": (datetime.fromisoformat(run["finished_at"]) - datetime.fromisoformat(run["started_at"])).total_seconds(),
            "calls": len(doc["model_calls"]),
            "completed_calls": len(completed),
            "calls_with_usage": len(tokens_known),
            "prompt_tokens": sum(call["prompt_tokens"] for call in tokens_known),
            "completion_tokens": sum(call["completion_tokens"] for call in tokens_known),
            "scope_expansions": len(run["report"].get("scope_expansions") or []),
            "evidence_references": len(doc.get("evidence") or {}),
        }
    if len(profiles) != 1 or next(iter(profiles))[0] != first["model"]:
        raise ValueError("两组实际模型调用的模型或配置不同")

    groups = list(exports)
    if secrets.randbelow(2):
        groups.reverse()
    key = dict(zip(("A", "B"), groups, strict=True))
    packet = {letter: blind_report(exports[group]["run"]["report"], candidate_fields=("cwe",)) for letter, group in key.items()}
    out.mkdir(parents=True)
    for name, content in (
        ("review.json", {"snapshot_digest": first["snapshot_digest"], "reports": packet}),
        ("key.json", key),
        ("metrics.json", metrics),
    ):
        (out / name).write_text(json.dumps(content, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
