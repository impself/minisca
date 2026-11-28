-- V3 ScanFlow：固定阶段拓扑 plan → investigate → verify → finalize 的持久化工作项。
-- 依赖边只由 Go 按固定阶段模板写入，每条边从较早阶段指向较晚阶段，环由构造排除，
-- 这里不做运行时环检。
--
-- finalize 的计数规则：plan 完成时创建唯一的 finalize，pending_deps 初值为调查数 N，
-- 此后始终等于未完成的调查数与已创建但未完成的复核数之和。只要还有调查未完成，
-- 它就不会降为 0，不会在后续调查的结果到来之前提前汇总。
--
-- generation 是任务代次：恢复一次递增一次，旧代次的工作项保留备查但不能被领取。
CREATE TABLE work_items (
    id            UUID PRIMARY KEY DEFAULT uuidv7(),
    scan_id       UUID NOT NULL REFERENCES tasks(id),
    run_id        UUID NOT NULL REFERENCES review_runs(id) ON DELETE CASCADE,
    kind          TEXT NOT NULL CHECK (kind IN ('plan', 'investigate', 'verify', 'finalize')),
    work_key      TEXT NOT NULL,
    generation    INT NOT NULL,
    status        TEXT NOT NULL CHECK (status IN ('waiting_deps', 'ready', 'running', 'succeeded', 'retry_wait', 'failed', 'skipped', 'cancelled')),
    pending_deps  INT NOT NULL DEFAULT 0,
    payload       JSONB NOT NULL DEFAULT '{}'::jsonb,
    result        JSONB,
    owner_id      TEXT,
    fencing_token BIGINT NOT NULL DEFAULT 0,
    lease_until   TIMESTAMPTZ,
    attempt       INT NOT NULL DEFAULT 0,
    max_attempts  INT NOT NULL DEFAULT 3,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 每个运行代次内 work_key 唯一：finalize 的 work_key 固定，所以一代只有一个汇总项；
-- 复核项的 work_key 必须带所属调查的标识，多段调查的候选才不会重名。
CREATE UNIQUE INDEX work_items_run_generation_key_uidx
    ON work_items(run_id, generation, work_key);

CREATE TABLE work_deps (
    run_id        UUID NOT NULL REFERENCES review_runs(id) ON DELETE CASCADE,
    generation    INT NOT NULL,
    upstream_id   UUID NOT NULL REFERENCES work_items(id) ON DELETE CASCADE,
    downstream_id UUID NOT NULL REFERENCES work_items(id) ON DELETE CASCADE,
    PRIMARY KEY (upstream_id, downstream_id)
);

-- Outbox：与工作项状态同一事务写入的待派发事件，未派发的按 seq 补投。
CREATE TABLE outbox_events (
    seq           BIGSERIAL PRIMARY KEY,
    work_id       UUID NOT NULL REFERENCES work_items(id) ON DELETE CASCADE,
    run_id        UUID NOT NULL REFERENCES review_runs(id) ON DELETE CASCADE,
    generation    INT NOT NULL,
    topic         TEXT NOT NULL,
    payload       JSONB NOT NULL DEFAULT '{}'::jsonb,
    dispatched_at TIMESTAMPTZ
);

CREATE INDEX outbox_events_undispatched_idx ON outbox_events(seq) WHERE dispatched_at IS NULL;

-- 工作项的业务生效记录：effect_id 稳定，payload_digest 是请求内容摘要。
-- 同一 effect_id 同摘要重发返回原结果，不同摘要拒绝。
CREATE TABLE work_effects (
    effect_id      TEXT PRIMARY KEY,
    work_id        UUID NOT NULL REFERENCES work_items(id) ON DELETE CASCADE,
    run_id         UUID NOT NULL REFERENCES review_runs(id) ON DELETE CASCADE,
    fencing_token  BIGINT NOT NULL,
    payload_digest TEXT NOT NULL,
    response       JSONB,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- control_state 是控制面状态，与执行状态 status 分开保存；领取工作项要求
-- control_state = 'active'。既有超预算暂停的运行映射为控制面暂停，
-- 恢复时由应用递增 generation。
ALTER TABLE review_runs
    ADD COLUMN generation INT NOT NULL DEFAULT 1,
    ADD COLUMN control_state TEXT NOT NULL DEFAULT 'active'
        CHECK (control_state IN ('active', 'paused', 'cancelled'));

UPDATE review_runs SET control_state = 'paused' WHERE status = 'paused';
