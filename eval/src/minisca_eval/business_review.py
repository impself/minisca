import json
import secrets
from pathlib import Path


def prepare_blind_review(single: Path, verify: Path, out: Path) -> None:
    exports = {
        "single": json.loads(single.read_text(encoding="utf-8")),
        "verify": json.loads(verify.read_text(encoding="utf-8")),
    }
    runs = {mode: doc["run"] for mode, doc in exports.items()}
    first, second = runs.values()
    if first["id"] == second["id"]:
        raise ValueError("两组必须是不同的审查运行")
    for field in (
        "task_id", "snapshot_digest", "parent_run_id", "composed_goal", "prior_findings",
        "business_context", "model", "max_calls", "max_tokens", "skill_version_ids",
    ):
        if first.get(field) != second.get(field):
            raise ValueError(f"两组的 {field} 不一致")
    if not first.get("business_context") or min(first["max_calls"], first["max_tokens"]) <= 0:
        raise ValueError("两组必须使用相同业务规则与明确的调用、Token 上限")

    calls = {}
    for mode, doc in exports.items():
        run = runs[mode]
        if run["status"] != "completed" or run["report"]["stop_reason"] != "model_concluded":
            raise ValueError(f"{mode} 组未完成，不能作为正常结论进入盲评")
        calls[mode] = [call for call in doc["model_calls"] if call["status"] != "denied"]
        if not any(call["purpose"] == "investigate" for call in calls[mode]):
            raise ValueError(f"{mode} 组没有真实调查调用")
    if any(call["purpose"] != "investigate" for call in calls["single"]):
        raise ValueError("单 Agent 组包含其它阶段的模型调用")
    if not any(call["purpose"] == "plan" for call in calls["verify"]):
        raise ValueError("复核组缺少规划阶段的模型调用")
    if {(call["model_name"], call.get("model_profile_id")) for group in calls.values() for call in group} != {
        (first["model"], calls["single"][0].get("model_profile_id")),
    }:
        raise ValueError("两组实际调用的模型或配置不同")

    modes = list(exports)
    if secrets.randbelow(2):
        modes.reverse()
    packet = {"rules": first["business_context"]["rules"], "reports": {}}
    key = {}
    for label, mode in zip(("A", "B"), modes, strict=True):
        run = runs[mode]
        packet["reports"][label] = blind_report(run["report"])
        key[label] = {"mode": mode, "run_id": run["id"], "source": str({"single": single, "verify": verify}[mode].resolve())}

    out.mkdir(parents=True, exist_ok=True)
    for name, content in (("review.json", packet), ("key.json", key)):
        (out / name).write_text(json.dumps(content, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")


def blind_report(report: dict, *, candidate_fields: tuple[str, ...] = ()) -> dict:
    groups = {
        "candidates": ("title", "description", "impact", "rule_ids", *candidate_fields),
        "excluded": ("title", "reason", "rule_ids"),
        "open_items": ("kind", "detail", "rule_ids"),
    }
    result = {}
    for group, fields in groups.items():
        items = []
        for index, item in enumerate(report[group], 1):
            entry = {"index": index, **{field: item[field] for field in fields if field in item}}
            if "location" in item:
                entry["location"] = {field: item["location"][field] for field in ("path", "start", "end")}
            for field in ("refs", "trace_steps"):
                if field in item:
                    entry[field] = [{k: v for k, v in ref.items() if k in ("path", "start", "end", "description")}
                                    for ref in item[field]]
            items.append(entry)
        result[group] = items
    return result
