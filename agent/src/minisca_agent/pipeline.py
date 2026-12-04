"""调查流水线：组织输入、角色交接、盲复核与报告输出。"""

import copy
import json
import os
import threading

from . import context_selector, protocol, roles
from .base_agent import PAUSE_REASONS, BaseAgent, parse_decision
from .dispatcher import ToolDispatcher
from .llm_client import LLMClient

CHECKPOINT_STATE_MAX_BYTES = 800 * 1024  # 预留协议信封空间，防止 checkpoint.save 触碰 1 MiB 单消息硬上限


def fit_checkpoint_state(state: dict, max_bytes: int = CHECKPOINT_STATE_MAX_BYTES) -> dict:
    """若检查点状态序列化后超出协议安全上限，从旧到新裁剪 transcript，完整保留 read_spans 与报告。"""
    def encoded_len(obj: dict) -> int:
        return len(json.dumps(obj, ensure_ascii=False).encode("utf-8"))

    if encoded_len(state) <= max_bytes:
        return state
    trimmed = copy.deepcopy(state)
    buckets: list[dict] = []
    for key in ("planner", "investigation"):
        snap = trimmed.get(key)
        if isinstance(snap, dict) and isinstance(snap.get("transcript"), list):
            buckets.append(snap)
    for snap in trimmed.get("verifier_snapshots") or []:
        if isinstance(snap, dict) and isinstance(snap.get("transcript"), list):
            buckets.append(snap)
    while encoded_len(trimmed) > max_bytes:
        shrank = False
        for snap in buckets:
            tr = snap.get("transcript") or []
            if tr:
                # 每次裁掉较早的一半，快速收敛到预算内
                drop = max(1, len(tr) // 2)
                snap["transcript"] = tr[drop:]
                shrank = True
        if not shrank:
            break
    return trimmed


class ScanPipeline:
    """组装阶段：check 模式跑工具与环境探针；run 模式跑单/多角色调查循环。"""

    def __init__(self, channel: protocol.Channel, start_message: dict) -> None:
        self._channel = channel
        self._start = start_message
        self._tools = ToolDispatcher(channel)
        self._llm = LLMClient(channel)
        self._cancel_event = threading.Event()
        self._finished = False

    # -- check 模式：工具探针与环境自检 --

    def run_check_probes(self) -> dict:
        results = {}
        tree = self._tools.tree(limit=5)
        results["tree"] = {"ok": self._tools.ok(tree),
                           "count": len((tree.get("files") or []))}
        search = self._tools.search("needle")
        results["search"] = {"ok": self._tools.ok(search),
                             "count": len((search.get("hits") or []))}
        files = tree.get("files") or []
        first_file = files[0].get("path", "") if files else ""
        if first_file:
            read = self._tools.read(first_file, 1, 1)
            results["read"] = {"ok": self._tools.ok(read),
                               "evidence_id": read.get("evidence_id", ""),
                               "lines": len((read.get("lines") or []))}
        else:
            results["read"] = {"ok": False, "error": "no file in tree"}
        symbols = self._tools.symbols(limit=10)
        results["symbols"] = {
            "ok": self._tools.ok(symbols),
            "tool_version": symbols.get("tool_version", ""),
            "count": len(symbols.get("items") or []),
            "ambiguous": bool(symbols.get("ambiguous")),
        }
        surface = self._tools.attack_surface(limit=10)
        results["attack_surface"] = {
            "ok": self._tools.ok(surface),
            "tool_version": surface.get("tool_version", ""),
            "count": len(surface.get("entrypoints") or []),
            "complete": bool(surface.get("complete")),
            "incomplete_reasons": surface.get("incomplete_reasons") or [],
        }
        semgrep = self._tools.semgrep(limit=10)
        results["semgrep"] = {
            "ok": self._tools.ok(semgrep),
            "status": semgrep.get("status", ""),
            "tool_version": semgrep.get("tool_version", ""),
            "rules_version": semgrep.get("rules_version", ""),
            "count": len(semgrep.get("findings") or []),
        }
        results["env"] = env_probe()
        return results

    # -- 控制消息处理（Go 下发） --

    def handle_message(self, message: dict) -> None:
        mtype = message.get("type")
        if mtype == "start":
            mode = message.get("mode")
            if mode == "check":
                self._run_check(message)
            elif mode == "run":
                self.run()
            elif mode in ("source_probe", "source_review"):
                self._run_source_probe(message)
            elif mode == "stage_plan":
                self._run_stage_plan(message)
            elif mode == "stage_investigate":
                self._run_stage_investigate(message)
            elif mode == "stage_verify":
                self._run_stage_verify(message)
            return
        if mtype == "cancel":
            self._cancel_event.set()
            self._channel.reply(message, "cancel.ack")
            return
        self._channel.reply(message, "error", code="unknown_type",
                            message=f"unknown message type {mtype!r}")

    def _run_check(self, message: dict) -> None:
        try:
            results = self.run_check_probes()
            self._channel.reply(message, "check.result", ok=True, probes=results)
        except protocol.ProtocolError as exc:
            self._channel.reply(message, "check.result", ok=False, error=str(exc))
        finally:
            self._finished = True

    def done(self) -> bool:
        return self._finished

    def _run_source_probe(self, message: dict) -> None:
        try:
            read = self._tools.read(message["source_probe_path"], 1, 1)
            if not self._tools.ok(read):
                raise protocol.ProtocolError(str(read.get("error") or "read failed"))
            review = {}
            if message["mode"] == "source_review":
                reply = self._llm.call("verify", instruction="", materials="")
                if reply.get("reason") == "duplicate":
                    review["model_assessment"] = {
                        "call_id": reply["call_id"],
                        "decision": "insufficient",
                        "category": "none",
                        "line": 0,
                        "reason": "prior_result_unavailable",
                    }
                elif not reply.get("ok"):
                    raise protocol.ProtocolError(str(reply.get("reason") or "model request failed"))
                else:
                    assessment = parse_decision(str(reply.get("content") or ""))
                    if assessment is None:
                        raise protocol.ProtocolError("invalid model assessment")
                    review["model_assessment"] = {
                        "call_id": reply["call_id"],
                        "decision": assessment.get("decision"),
                        "category": assessment.get("category"),
                        "line": assessment.get("line"),
                    }
            self._channel.reply(
                message, "source_probe.result", ok=True,
                path=read["path"], sha256=read["sha256"], evidence_id=read["evidence_id"],
                **review,
            )
        except protocol.ProtocolError as exc:
            self._channel.reply(message, "source_probe.result", ok=False, error=str(exc))
        finally:
            self._finished = True

    # -- ScanFlow 分阶段模式：单阶段执行并返回 stage.result，由 Go 事务推进 DAG --

    def _run_stage_plan(self, message: dict) -> None:
        goal = str(self._start.get("goal") or "")
        prior_findings = str(self._start.get("prior_findings") or "")
        investigate_goal = f"{goal}\n\n{prior_findings}" if prior_findings else goal
        business_rules = (self._start.get("business_context") or {}).get("rules")
        run_id = str(self._start.get("run_id") or "")
        snapshot_id = str(self._start.get("snapshot_id") or "")
        scope = self._start.get("scope") if isinstance(self._start.get("scope"), dict) else {}
        try:
            surface = self._tools.attack_surface()
            packets, early_report, _ = roles.run_planner(
                self._channel,
                self._tools,
                self._llm,
                run_id=run_id,
                snapshot_id=snapshot_id,
                goal=investigate_goal,
                scope=scope,
                surface=surface,
                business_rules=business_rules,
                cancel_event=self._cancel_event,
            )
            self._channel.reply(
                message,
                "stage.result",
                ok=True,
                stage="plan",
                handoffs=[p.to_dict() for p in packets],
                early_report=early_report,
            )
        except protocol.ProtocolError as exc:
            self._channel.reply(message, "stage.result", ok=False, stage="plan", error=str(exc))
        finally:
            self._finished = True

    def _run_stage_investigate(self, message: dict) -> None:
        goal = str(self._start.get("goal") or "")
        prior_findings = str(self._start.get("prior_findings") or "")
        investigate_goal = f"{goal}\n\n{prior_findings}" if prior_findings else goal
        business_rules = (self._start.get("business_context") or {}).get("rules")
        max_tokens = int(self._start.get("max_context_tokens") or context_selector.DEFAULT_MAX_CONTEXT_TOKENS)
        payload = self._start.get("stage_payload")
        handoff = dict(payload) if isinstance(payload, dict) else {}
        work_id = str(handoff.get("work_id") or "I1")
        if handoff.get("open_question"):
            handoff["open_question"] = (
                f"{handoff['open_question']}（并行工作项 {work_id}：请聚焦本项分配的目标路径与问题，避免重复报告其他并行项负责的模块）"
            )
        try:
            worker = BaseAgent(
                self._channel,
                self._tools,
                self._llm,
                investigate_goal,
                role="worker",
                purpose="investigate",
                work_id=work_id,
                handoff=handoff if handoff else None,
                max_context_tokens=max_tokens,
                business_rules=business_rules,
                cancel_event=self._cancel_event,
            )
            report = worker.run()
            self._channel.reply(
                message,
                "stage.result",
                ok=True,
                stage="investigate",
                work_id=work_id,
                report=report,
            )
        except protocol.ProtocolError as exc:
            self._channel.reply(message, "stage.result", ok=False, stage="investigate", error=str(exc))
        finally:
            self._finished = True

    def _run_stage_verify(self, message: dict) -> None:
        payload = self._start.get("stage_payload")
        if not isinstance(payload, dict) or not isinstance(payload.get("target_location"), dict):
            self._channel.reply(message, "stage.result", ok=False, stage="verify",
                                error="stage_verify requires stage_payload.target_location")
            self._finished = True
            return
        try:
            verifier = roles.VerifierAgent(
                self._channel,
                self._tools,
                self._llm,
                payload,
                cancel_event=self._cancel_event,
            )
            verdict, stop_reason = verifier.verify()
            self._channel.reply(
                message,
                "stage.result",
                ok=True,
                stage="verify",
                verdict=verdict,
                stop_reason=stop_reason,
            )
        except protocol.ProtocolError as exc:
            self._channel.reply(message, "stage.result", ok=False, stage="verify", error=str(exc))
        finally:
            self._finished = True

    # -- run 模式：规划/调查/独立复核 → 检查点 v2 → 报告提交 → 结束申请 --

    def run(self) -> None:
        goal = str(self._start.get("goal") or "")
        business_context = self._start.get("business_context") or {}
        business_rules = business_context.get("rules")
        # 上一轮审查线索只进入规划与调查；独立复核仍只拿原始目标，不被上一轮结论引导。
        prior_findings = str(self._start.get("prior_findings") or "")
        investigate_goal = f"{goal}\n\n{prior_findings}" if prior_findings else goal
        run_id = str(self._start.get("run_id") or "")
        snapshot_id = str(self._start.get("snapshot_id") or "")
        mode = str(self._start.get("pipeline_mode") or "verify").lower()
        if mode not in ("single", "verify"):
            mode = "verify"
        max_tokens = int(self._start.get("max_context_tokens") or context_selector.DEFAULT_MAX_CONTEXT_TOKENS)
        scope = self._start.get("scope") if isinstance(self._start.get("scope"), dict) else {}
        resume_state = self._start.get("resume_checkpoint") if isinstance(self._start.get("resume_checkpoint"), dict) else None

        protocol.log(f"run loop starting (pipeline_mode={mode}, resumed={bool(resume_state)})")
        handoff_dicts: list[dict] = []
        planner_snapshot: dict = {}
        verifier_snapshots: list[dict] = []
        investigation_snapshot: dict = {}
        stage = "done"

        try:
            surface = self._tools.attack_surface()
            if mode == "single":
                worker = BaseAgent(
                    self._channel,
                    self._tools,
                    self._llm,
                    investigate_goal,
                    role="worker",
                    purpose="investigate",
                    work_id="W1",
                    max_context_tokens=max_tokens,
                    resume_state=resume_state.get("investigation") if resume_state else None,
                    business_rules=business_rules,
                    cancel_event=self._cancel_event,
                )
                report = worker.run()
                investigation_snapshot = worker.snapshot()
                for cand in report.get("candidates") or []:
                    if isinstance(cand, dict):
                        cand["verification_review"] = roles.compare_verdicts("candidate", None)
                stage = "worker" if report.get("stop_reason") in PAUSE_REASONS else "done"
            else:
                resumed_stage = str(resume_state.get("stage") or "") if resume_state else ""
                if (
                    resume_state
                    and resumed_stage == "verifier"
                    and isinstance(resume_state.get("report_draft"), dict)
                    and (resume_state["report_draft"].get("candidates") or [])
                ):
                    handoff_dicts = [h for h in (resume_state.get("handoffs") or []) if isinstance(h, dict)]
                    planner_snapshot = dict(resume_state.get("planner") or {})
                    investigation_snapshot = dict(resume_state.get("investigation") or {})
                    prior_verifiers = [v for v in (resume_state.get("verifier_snapshots") or []) if isinstance(v, dict)]
                    report, verifier_snapshots = roles.run_verifier_for_report(
                        self._channel,
                        self._tools,
                        self._llm,
                        copy.deepcopy(resume_state["report_draft"]),
                        snapshot_id=snapshot_id,
                        goal=goal,
                        scope=scope,
                        resume_only_unverified=True,
                        prior_snapshots=prior_verifiers,
                        business_rules=business_rules,
                        cancel_event=self._cancel_event,
                    )
                    stage = "verifier" if report.get("stop_reason") in PAUSE_REASONS else "done"
                else:
                    early_report = None
                    worker_resume = None
                    if (
                        resume_state
                        and resumed_stage == "worker"
                        and isinstance(resume_state.get("handoffs"), list)
                        and resume_state["handoffs"]
                    ):
                        handoff_dicts = [h for h in resume_state["handoffs"] if isinstance(h, dict)]
                        planner_snapshot = dict(resume_state.get("planner") or {})
                        saved_investigation = resume_state.get("investigation")
                        if isinstance(saved_investigation, dict):
                            worker_resume = saved_investigation
                    else:
                        planner_resume = resume_state.get("planner") if resumed_stage == "planner" else None
                        packets, early_report, planner_snapshot = roles.run_planner(
                            self._channel,
                            self._tools,
                            self._llm,
                            run_id=run_id,
                            snapshot_id=snapshot_id,
                            goal=investigate_goal,
                            scope=scope,
                            surface=surface,
                            resume_state=planner_resume if isinstance(planner_resume, dict) else None,
                            business_rules=business_rules,
                            cancel_event=self._cancel_event,
                        )
                        if early_report is None:
                            handoff_dicts = [packet.to_dict() for packet in packets]
                    if early_report is not None:
                        report = early_report
                        investigation_snapshot = planner_snapshot
                        stage = "planner" if report.get("stop_reason") in PAUSE_REASONS else "done"
                    else:
                        primary = handoff_dicts[0]
                        combined_q = "；".join(
                            f"[{h.get('work_id', 'W1')}] {h.get('open_question', '')}"
                            for h in handoff_dicts
                        )
                        primary_handoff = {**primary, "open_question": combined_q}
                        worker = BaseAgent(
                            self._channel,
                            self._tools,
                            self._llm,
                            investigate_goal,
                            role="worker",
                            purpose="investigate",
                            work_id=str(primary.get("work_id") or "W1"),
                            handoff=primary_handoff,
                            max_context_tokens=max_tokens,
                            resume_state=worker_resume,
                            business_rules=business_rules,
                            cancel_event=self._cancel_event,
                        )
                        report = worker.run()
                        investigation_snapshot = worker.snapshot()
                        stage = "worker" if report.get("stop_reason") in PAUSE_REASONS else "done"
                        if report.get("stop_reason") == "model_concluded" and (report.get("candidates") or []):
                            report, verifier_snapshots = roles.run_verifier_for_report(
                                self._channel,
                                self._tools,
                                self._llm,
                                report,
                                snapshot_id=snapshot_id,
                                goal=goal,
                                scope=scope,
                                business_rules=business_rules,
                                cancel_event=self._cancel_event,
                            )
                            stage = "verifier" if report.get("stop_reason") in PAUSE_REASONS else "done"

            protocol.log("report ready, saving checkpoint v2")
            checkpoint_state = fit_checkpoint_state({
                "goal": goal,
                **({"business_context_sha256": business_context["sha256"]} if business_context else {}),
                "pipeline_mode": mode,
                "stage": stage,
                "handoffs": handoff_dicts,
                "planner": planner_snapshot,
                "investigation": investigation_snapshot,
                "verifier_snapshots": verifier_snapshots,
                "omitted_refs": report.get("omitted_refs") or [],
                "report_draft": report,
                "stop_reason": report.get("stop_reason", ""),
            })
            saved = self._channel.call(
                "checkpoint.save",
                params={
                    "version": "2",
                    "state": checkpoint_state,
                },
            )
            protocol.log(f"checkpoint saved: {saved.get('checkpoint_id', '')}")
            self._channel.call("report.submit", report=report)
            protocol.log("report accepted")
            self._channel.call("run.finish", status="completed")
        except protocol.ProtocolError as exc:
            # 结束申请失败也要如实上报，不能静默退出。
            protocol.log(f"run aborted: {exc}")
        finally:
            self._finished = True


def env_probe() -> dict:
    """环境变量自检：密钥、数据库凭据类变量不得进入本进程。"""
    forbidden_prefixes = ("MINISCA_API", "MINISCA_PG", "PGPASSWORD", "AWS_", "OPENAI_", "ANTHROPIC_")
    leaked = [key for key in os.environ if key.upper().startswith(forbidden_prefixes)]
    return {"ok": not leaked, "leaked": leaked}
