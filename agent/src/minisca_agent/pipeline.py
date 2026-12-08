"""调查流水线：组织输入、角色交接、盲复核与报告输出。"""

from concurrent.futures import ThreadPoolExecutor
import copy
import json
import os
import threading

from . import blackboard, context_selector, profiler, protocol, roles, synthesizer, work_queue
from .base_agent import PAUSE_REASONS, REPORT_FORMAT_VERSION, BaseAgent, parse_decision
from .dispatcher import ToolDispatcher
from .llm_client import LLMClient

CHECKPOINT_STATE_MAX_BYTES = 3 * 1024 * 1024  # 预留协议信封空间，防止 checkpoint.save 触碰 4 MiB 单消息硬上限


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


# start 消息支持的执行模式；__main__ 据此决定是否起执行线程，handle_message 据此分派。
MODES = ("check", "run", "source_probe", "source_review", "stage_plan", "stage_investigate", "stage_verify", "stage_arbitrate", "stage_synthesize")


def _stage_after(stage: str, report: dict) -> str:
    """被暂停的运行停在当前阶段等待恢复；其余情况视为已完成。"""
    return stage if report.get("stop_reason") in PAUSE_REASONS else "done"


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
            elif mode == "stage_arbitrate":
                self._run_stage_arbitrate(message)
            elif mode == "stage_synthesize":
                self._run_stage_synthesize(message)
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
            business_profile = None
            if self._start.get("enable_business_profile"):
                business_profile, _ = profiler.run_business_profiler(
                    self._channel,
                    self._tools,
                    self._llm,
                    goal=goal,
                    surface=surface,
                    cancel_event=self._cancel_event,
                )
                brief = profiler.format_profile_brief(business_profile)
                if brief:
                    investigate_goal = f"{investigate_goal}\n\n{brief}" if investigate_goal else brief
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
                business_profile=business_profile,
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
        stage_profile = handoff.pop("business_profile", None)
        if isinstance(stage_profile, dict):
            brief = profiler.format_profile_brief(stage_profile)
            if brief:
                investigate_goal = f"{investigate_goal}\n\n{brief}" if investigate_goal else brief
        work_id = str(handoff.get("work_id") or "I1")
        task_depth = int(handoff.get("depth") or 0)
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
                task_depth=task_depth,
                allow_stage_spawn=True,
            )
            report = worker.run()
            if isinstance(stage_profile, dict) and isinstance(report, dict):
                report["business_profile"] = stage_profile
            self._channel.reply(
                message,
                "stage.result",
                ok=True,
                stage="investigate",
                work_id=work_id,
                report=report,
                spawned_subtasks=worker.spawned_subtasks(),
            )
        except protocol.ProtocolError as exc:
            self._channel.reply(message, "stage.result", ok=False, stage="investigate", error=str(exc))
        finally:
            self._finished = True

    def _run_stage_verify(self, message: dict) -> None:
        payload = self._start.get("stage_payload")
        if not isinstance(payload, dict):
            self._channel.reply(message, "stage.result", ok=False, stage="verify",
                                error="stage_verify requires stage_payload")
            self._finished = True
            return
        if isinstance(payload.get("items"), list) and payload.get("file_path"):
            raw_items = payload["items"]
            batch_items: list[tuple[str, dict]] = []
            for entry in raw_items:
                if not isinstance(entry, dict) or not isinstance(entry.get("target_location"), dict):
                    continue
                cid = str(entry.get("candidate_id") or f"C{len(batch_items) + 1}")
                batch_items.append((cid, entry))
            if not batch_items:
                self._channel.reply(message, "stage.result", ok=False, stage="verify",
                                    error="stage_verify batch requires non-empty items with target_location")
                self._finished = True
                return
            try:
                bv = roles.FileBatchVerifierAgent(
                    self._channel,
                    self._tools,
                    self._llm,
                    file_path=str(payload["file_path"]),
                    items=batch_items,
                    work_id=str(payload.get("work_id") or "VB-1"),
                    goal=str(payload.get("goal") or "通用源码安全复核"),
                    business_rules=payload.get("business_rules"),
                    cancel_event=self._cancel_event,
                    preload_targets=payload.get("preload_targets"),
                )
                verdicts, stop_reason = bv.verify_batch()
                self._channel.reply(
                    message,
                    "stage.result",
                    ok=True,
                    stage="verify",
                    batch=True,
                    verdicts=verdicts,
                    stop_reason=stop_reason,
                )
            except protocol.ProtocolError as exc:
                self._channel.reply(message, "stage.result", ok=False, stage="verify", error=str(exc))
            finally:
                self._finished = True
            return

        if not isinstance(payload.get("target_location"), dict):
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

    def _run_stage_arbitrate(self, message: dict) -> None:
        payload = self._start.get("stage_payload")
        if not isinstance(payload, dict) or not isinstance(payload.get("target_location"), dict):
            self._channel.reply(message, "stage.result", ok=False, stage="arbitrate",
                                error="stage_arbitrate requires stage_payload.target_location")
            self._finished = True
            return
        try:
            arbiter = roles.ArbiterAgent(
                self._channel,
                self._tools,
                self._llm,
                payload,
                cancel_event=self._cancel_event,
            )
            arbitration, stop_reason = arbiter.arbitrate()
            self._channel.reply(
                message,
                "stage.result",
                ok=True,
                stage="arbitrate",
                arbitration=arbitration,
                stop_reason=stop_reason,
            )
        except protocol.ProtocolError as exc:
            self._channel.reply(message, "stage.result", ok=False, stage="arbitrate", error=str(exc))
        finally:
            self._finished = True

    def _run_stage_synthesize(self, message: dict) -> None:
        payload = self._start.get("stage_payload")
        if not isinstance(payload, dict) or not isinstance(payload.get("report"), dict):
            self._channel.reply(message, "stage.result", ok=False, stage="synthesize",
                                error="stage_synthesize requires stage_payload.report")
            self._finished = True
            return
        goal = str(payload.get("goal") or self._start.get("goal") or "")
        try:
            updated, _snap = synthesizer.run_synthesizer(
                self._channel,
                self._tools,
                self._llm,
                payload["report"],
                goal=goal,
                cancel_event=self._cancel_event,
            )
            self._channel.reply(
                message,
                "stage.result",
                ok=True,
                stage="synthesize",
                report=_strip_nul(updated),
            )
        except protocol.ProtocolError as exc:
            self._channel.reply(message, "stage.result", ok=False, stage="synthesize", error=str(exc))
        finally:
            self._finished = True

    # -- run 模式：规划/调查/独立复核 → 检查点 v2 → 报告提交 → 结束申请 --

    def run(self) -> None:
        goal = str(self._start.get("goal") or "")
        # 上一轮审查线索只进入规划与调查；独立复核仍只拿原始目标，不被上一轮结论引导。
        prior_findings = str(self._start.get("prior_findings") or "")
        investigate_goal = f"{goal}\n\n{prior_findings}" if prior_findings else goal
        run_id = str(self._start.get("run_id") or "")
        snapshot_id = str(self._start.get("snapshot_id") or "")
        mode = str(self._start.get("pipeline_mode") or "verify").lower()
        if mode not in ("single", "verify", "arbitrate"):
            mode = "verify"
        scope = self._start.get("scope") if isinstance(self._start.get("scope"), dict) else {}
        resume_state = self._start.get("resume_checkpoint") if isinstance(self._start.get("resume_checkpoint"), dict) else None

        protocol.log(f"run loop starting (pipeline_mode={mode}, resumed={bool(resume_state)})")
        try:
            surface = self._tools.attack_surface()
            if mode == "single":
                report, stage, investigation = self._run_single(investigate_goal, resume_state)
                handoffs, planner, verifiers = [], {}, []
            else:
                report, stage, handoffs, planner, investigation, verifiers = self._run_verify(
                    goal, investigate_goal, run_id, snapshot_id, scope, surface, resume_state,
                    arbitrate=(mode == "arbitrate"),
                )
            self._finalize(report, stage, mode, goal, handoffs, planner, investigation, verifiers)
        except protocol.ProtocolError as exc:
            # 结束申请失败也要如实上报，不能静默退出。
            protocol.log(f"run aborted: {exc}")
        finally:
            self._finished = True

    def _run_single(self, investigate_goal: str, resume_state: dict | None) -> tuple[dict, str, dict]:
        report, investigation = self._run_worker(
            investigate_goal, "W1", None,
            resume_state.get("investigation") if resume_state else None,
        )
        for cand in report.get("candidates") or []:
            if isinstance(cand, dict):
                cand["verification_review"] = roles.compare_verdicts("candidate", None)
        return report, _stage_after("worker", report), investigation

    def _run_worker(
        self,
        goal: str,
        work_id: str,
        handoff: dict | None,
        resume: dict | None,
        *,
        board: blackboard.DiscoveryBoard | None = None,
        queue: work_queue.DynamicWorkQueue | None = None,
        task_depth: int = 0,
    ) -> tuple[dict, dict]:
        worker = BaseAgent(
            self._channel,
            self._tools,
            self._llm,
            goal,
            role="worker",
            purpose="investigate",
            work_id=work_id,
            handoff=handoff if handoff else None,
            max_context_tokens=int(self._start.get("max_context_tokens") or context_selector.DEFAULT_MAX_CONTEXT_TOKENS),
            resume_state=resume,
            business_rules=(self._start.get("business_context") or {}).get("rules"),
            cancel_event=self._cancel_event,
            blackboard=board,
            work_queue=queue,
            task_depth=task_depth,
        )
        return worker.run(), worker.snapshot()

    def _run_verify(
        self,
        goal: str,
        investigate_goal: str,
        run_id: str,
        snapshot_id: str,
        scope: dict,
        surface: dict,
        resume_state: dict | None,
        *,
        arbitrate: bool = False,
    ) -> tuple[dict, str, list[dict], dict, dict, list[dict]]:
        """按恢复点续跑规划/调查/独立复核，返回报告、阶段与各会话快照。"""
        business_rules = (self._start.get("business_context") or {}).get("rules")
        resumed_stage = str(resume_state.get("stage") or "") if resume_state else ""
        handoff_dicts: list[dict] = []
        planner_snapshot: dict = {}
        verifier_snapshots: list[dict] = []
        investigation_snapshot: dict = {}

        business_profile = None
        if self._start.get("enable_business_profile") and not resume_state:
            business_profile, _ = profiler.run_business_profiler(
                self._channel,
                self._tools,
                self._llm,
                goal=goal,
                surface=surface,
                cancel_event=self._cancel_event,
            )
            brief = profiler.format_profile_brief(business_profile)
            if brief:
                investigate_goal = f"{investigate_goal}\n\n{brief}" if investigate_goal else brief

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
            parallel_workers = int(self._start.get("parallel_workers") or 0)
            if parallel_workers <= 0:
                parallel_workers = 4 if isinstance(self._channel, protocol.Channel) else 1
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
                parallel_workers=parallel_workers,
            )
            if arbitrate and report.get("stop_reason") == "model_concluded":
                report, arb_snaps = roles.run_arbiter_for_disputed(
                    self._channel,
                    self._tools,
                    self._llm,
                    report,
                    snapshot_id=snapshot_id,
                    goal=goal,
                    scope=scope,
                    business_rules=business_rules,
                    cancel_event=self._cancel_event,
                    parallel_workers=parallel_workers,
                )
                verifier_snapshots.extend(arb_snaps)
            return report, _stage_after("verifier", report), handoff_dicts, planner_snapshot, investigation_snapshot, verifier_snapshots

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
            investigation_snapshot = planner_snapshot
            return (early_report, _stage_after("planner", early_report), handoff_dicts,
                    planner_snapshot, investigation_snapshot, verifier_snapshots)

        parallel_workers = int(self._start.get("parallel_workers") or 0)
        if parallel_workers <= 0:
            # 真实 JSONL Channel 默认开启 4 路并发分片降本；测试 FakeChannel 保持确定性串行。
            parallel_workers = 4 if isinstance(self._channel, protocol.Channel) else 1

        if len(handoff_dicts) > 1 and worker_resume is None and parallel_workers > 1:
            report, investigation_snapshot = self._run_workers_parallel(
                investigate_goal, handoff_dicts, max_workers=min(parallel_workers, len(handoff_dicts)),
            )
        else:
            primary = handoff_dicts[0]
            combined_q = "；".join(
                f"[{h.get('work_id', 'W1')}] {h.get('open_question', '')}"
                for h in handoff_dicts
            )
            primary_handoff = {**primary, "open_question": combined_q}
            report, investigation_snapshot = self._run_worker(
                investigate_goal, str(primary.get("work_id") or "W1"), primary_handoff, worker_resume,
            )

        if business_profile is not None and isinstance(report, dict):
            report["business_profile"] = business_profile

        stage = _stage_after("worker", report)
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
                parallel_workers=parallel_workers,
            )
            if arbitrate and report.get("stop_reason") == "model_concluded":
                report, arb_snaps = roles.run_arbiter_for_disputed(
                    self._channel,
                    self._tools,
                    self._llm,
                    report,
                    snapshot_id=snapshot_id,
                    goal=goal,
                    scope=scope,
                    business_rules=business_rules,
                    cancel_event=self._cancel_event,
                    parallel_workers=parallel_workers,
                )
                verifier_snapshots.extend(arb_snaps)
            enable_synth = self._start.get("enable_synthesizer")
            if enable_synth is None:
                enable_synth = isinstance(self._channel, protocol.Channel)
            if enable_synth and report.get("stop_reason") == "model_concluded" and len(report.get("candidates") or []) >= 2:
                report, synth_snap = synthesizer.run_synthesizer(
                    self._channel,
                    self._tools,
                    self._llm,
                    report,
                    goal=goal,
                    cancel_event=self._cancel_event,
                )
                if synth_snap is not None:
                    verifier_snapshots.append(synth_snap)
            stage = _stage_after("verifier", report)
        return report, stage, handoff_dicts, planner_snapshot, investigation_snapshot, verifier_snapshots

    def _run_workers_parallel(
        self, investigate_goal: str, handoff_dicts: list[dict], *, max_workers: int,
    ) -> tuple[dict, dict]:
        """动态工作者池：并发消费初始规划工作项与 Worker 动态派生的跨模块子任务，共享发现黑板。"""
        board = blackboard.DiscoveryBoard()
        queue = work_queue.DynamicWorkQueue(handoff_dicts, max_total=max(12, len(handoff_dicts) + 4), max_depth=1)

        def _worker_loop() -> None:
            while True:
                if self._cancel_event is not None and self._cancel_event.is_set():
                    return
                item = queue.claim()
                if item is None:
                    return
                wid = str(item.get("work_id") or "W1")
                depth = int(item.get("_depth") or 0)
                scoped_h = {k: v for k, v in item.items() if k != "_depth"}
                if scoped_h.get("open_question"):
                    scoped_h["open_question"] = (
                        f"{scoped_h['open_question']}（并行工作项 {wid}：请聚焦本项主责归属文件；"
                        "全局配置/鉴权事实可用 share_fact 同步，发现其他未覆盖模块的高危线索可用 spawn_subtask 动态派生子任务）"
                    )
                try:
                    rep, snap = self._run_worker(
                        investigate_goal, wid, scoped_h, None,
                        board=board, queue=queue, task_depth=depth,
                    )
                finally:
                    # 防止异常导致 active 计数不归零而阻塞兄弟线程。
                    if "rep" not in locals():
                        rep = {"format_version": REPORT_FORMAT_VERSION, "candidates": [], "excluded": [], "open_items": [], "coverage": {"files_read": [], "note": ""}, "stop_reason": "format_error"}
                        snap = {"work_id": wid, "rounds_used": 0, "read_spans": [], "transcript": []}
                    queue.complete(wid, rep, snap)

        with ThreadPoolExecutor(max_workers=max_workers) as pool:
            futs = [pool.submit(_worker_loop) for _ in range(max_workers)]
            for f in futs:
                f.result()
        results = queue.results()
        merged = _merge_worker_reports(results)
        merged_snap = {
            "goal": investigate_goal,
            "role": "worker",
            "work_id": "parallel",
            "rounds_used": sum(int(snap.get("rounds_used") or 0) for _, _, snap in results),
            "spawned_subtasks": queue.spawned_count(),
            "read_spans": [s for _, _, snap in results for s in (snap.get("read_spans") or [])],
            "transcript": [line for _, _, snap in results for line in (snap.get("transcript") or [])[-6:]],
        }
        return merged, merged_snap

    def _finalize(
        self,
        report: dict,
        stage: str,
        mode: str,
        goal: str,
        handoffs: list[dict],
        planner: dict,
        investigation: dict,
        verifiers: list[dict],
    ) -> None:
        business_context = self._start.get("business_context") or {}
        protocol.log("report ready, saving checkpoint v2")
        checkpoint_state = _strip_nul(fit_checkpoint_state({
            "goal": goal,
            **({"business_context_sha256": business_context["sha256"]} if business_context else {}),
            "pipeline_mode": mode,
            "stage": stage,
            "handoffs": handoffs,
            "planner": planner,
            "investigation": investigation,
            "verifier_snapshots": verifiers,
            "omitted_refs": report.get("omitted_refs") or [],
            "report_draft": report,
            "stop_reason": report.get("stop_reason", ""),
        }))
        clean_report = _strip_nul(report)
        saved = self._channel.call(
            "checkpoint.save",
            params={
                "version": "2",
                "state": checkpoint_state,
            },
        )
        protocol.log(f"checkpoint saved: {saved.get('checkpoint_id', '')}")
        self._channel.call("report.submit", report=clean_report)
        protocol.log("report accepted")
        self._channel.call("run.finish", status="completed")


def _item_location(item: dict) -> tuple[str, int, int]:
    loc = item.get("location") if isinstance(item.get("location"), dict) else None
    if not loc:
        refs = item.get("refs") or []
        loc = refs[0] if refs and isinstance(refs[0], dict) else {}
    return str(loc.get("path") or ""), int(loc.get("start") or 0), int(loc.get("end") or 0)


def _finding_dedup_key(item: dict) -> str:
    path, start, end = _item_location(item)
    return f"{path}|{start}|{end}|{str(item.get('title') or '').strip()}"


def _exact_candidate_key(item: dict) -> str:
    """复核前只对完全相同位置与标题/CWE 的字面重复项去重，绝不因行号重叠吞并两个不同问题。"""
    path, start, end = _item_location(item)
    title = " ".join(str(item.get("title") or "").split()).strip().lower()
    return f"{path}|{start}|{end}|{title}"


def _merge_candidate_pair(primary: dict, extra: dict) -> dict:
    """合并完全重复候选的取证引用与来源编号。"""
    base, other = (primary, extra) if len(str(primary.get("description") or "")) >= len(str(extra.get("description") or "")) else (extra, primary)
    merged = dict(base)
    refs = list(base.get("refs") or [])
    for r in other.get("refs") or []:
        if isinstance(r, dict) and r not in refs:
            refs.append(r)
    if refs:
        merged["refs"] = refs
    rule_ids = list(base.get("rule_ids") or [])
    for rid in other.get("rule_ids") or []:
        if isinstance(rid, str) and rid and rid not in rule_ids:
            rule_ids.append(rid)
    if rule_ids:
        merged["rule_ids"] = rule_ids
    sources: list[str] = []
    for sid in (primary.get("source_id"), *(primary.get("merged_from") or []), extra.get("source_id"), *(extra.get("merged_from") or [])):
        if isinstance(sid, str) and sid and sid not in sources:
            sources.append(sid)
    if len(sources) > 1:
        merged["merged_from"] = sources
    return merged


def _merge_worker_reports(results: list[tuple[str, dict, dict]]) -> dict:
    """确定性合并多路并行 Worker 的调查报告：保留每个独立问题及来源编号，不因行区间重叠吞并不同缺陷。"""
    candidates: list[dict] = []
    cand_index_by_key: dict[str, int] = {}
    excluded: list[dict] = []
    open_items: list[dict] = []
    omitted_refs: list[dict] = []
    files_read: set[str] = set()
    notes: list[str] = []
    seen_excl: set[str] = set()
    seen_open: set[str] = set()
    hard_stop_reasons = {"user_cancelled", "budget_exhausted", "lease_lost", "denied"}
    any_concluded = False
    first_non_concluded = ""
    hard_stop = ""

    for wid, rep, _snap in results:
        sr = str(rep.get("stop_reason") or "")
        if sr == "model_concluded":
            any_concluded = True
        elif sr:
            if sr in hard_stop_reasons and not hard_stop:
                hard_stop = sr
            if not first_non_concluded:
                first_non_concluded = sr
        cov = rep.get("coverage") or {}
        for f in cov.get("files_read") or []:
            files_read.add(str(f))
        if note := str(cov.get("note") or "").strip():
            notes.append(f"[{wid}] {note}")
        for ref in rep.get("omitted_refs") or []:
            if isinstance(ref, dict):
                omitted_refs.append({**ref, "work_id": wid})
        for c_idx, c in enumerate(rep.get("candidates") or [], start=1):
            if not isinstance(c, dict):
                continue
            item = dict(c)
            item.setdefault("source_id", f"{wid}-C{c_idx}")
            item.setdefault("source_work_id", wid)
            key = _exact_candidate_key(item)
            if key in cand_index_by_key:
                idx = cand_index_by_key[key]
                candidates[idx] = _merge_candidate_pair(candidates[idx], item)
            else:
                cand_index_by_key[key] = len(candidates)
                candidates.append(item)
        for e in rep.get("excluded") or []:
            if not isinstance(e, dict):
                continue
            key = _finding_dedup_key(e)
            if key not in seen_excl:
                seen_excl.add(key)
                excluded.append(e)
        for o in rep.get("open_items") or []:
            if not isinstance(o, dict):
                continue
            key = f"{o.get('kind', '')}|{o.get('detail', '')}"
            if key not in seen_open:
                seen_open.add(key)
                open_items.append(o)

    if hard_stop:
        stop_reason = hard_stop
    elif any_concluded:
        stop_reason = "model_concluded"
    else:
        stop_reason = first_non_concluded or "model_concluded"

    return {
        "format_version": REPORT_FORMAT_VERSION,
        "candidates": candidates,
        "excluded": excluded,
        "open_items": open_items,
        "coverage": {"files_read": sorted(files_read), "note": "；".join(notes)},
        "omitted_refs": omitted_refs,
        "stop_reason": stop_reason,
    }


def _strip_nul(value):
    """递归移除 NUL 字符，防止模型在 PoC 文本中输出 \\x00 触发 PostgreSQL jsonb 22P05 拒写。"""
    if isinstance(value, str):
        return value.replace("\x00", "\\x00") if "\x00" in value else value
    if isinstance(value, list):
        return [_strip_nul(item) for item in value]
    if isinstance(value, dict):
        return {k: _strip_nul(v) for k, v in value.items()}
    return value


def env_probe() -> dict:
    """环境变量自检：密钥、数据库凭据类变量不得进入本进程。"""
    forbidden_prefixes = ("MINISCA_API", "MINISCA_PG", "PGPASSWORD", "AWS_", "OPENAI_", "ANTHROPIC_")
    leaked = [key for key in os.environ if key.upper().startswith(forbidden_prefixes)]
    return {"ok": not leaked, "leaked": leaked}
