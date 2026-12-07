package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/llm"
	"github.com/impself/minisca/internal/modelgate"
	"github.com/impself/minisca/internal/modelproxy"
	"github.com/impself/minisca/internal/store"
	"github.com/jackc/pgx/v5/pgconn"
)

// TestWorkerIsolationModesAndDBRoleGrants 验证 P1/P2 四项隔离与版本绑定不变量：
//  1. 默认无模型隔离模式（ForceGatewayLLM=true, LLM=nil）即使数据库存在生效 model_profiles，
//     resolveScanLLM 也拒绝模型调用且绝不读取数据库密钥；
//  2. 启用内网网关模式（ForceGatewayLLM=true, LLM=gateway）时，Worker 仅向网关获取非敏感的
//     (model, profile_id, config_version)，授权账本记录的 model_name 与 model_profile_id 严格与生效配置一致；
//  3. 管理员在授权与发送之间保留同一 profile_id 更新模型/地址/密钥（UpdateModelProfile）时，
//     先前绑定的客户端发往网关被 HTTP 409 Conflict 拒绝且上游收到 0 次转发请求；
//  4. 迁移 032 授予的 minisca_worker_role 物理禁止查询 model_profiles 表（SQLSTATE 42501），
//     但允许正常读写 tasks/model_calls（含引用 model_profile_id 外键）。
func TestWorkerIsolationModesAndDBRoleGrants(t *testing.T) {
	s := newTestService(t)
	ctx := t.Context()

	var upstreamHits atomic.Int32
	upstreamProbe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(upstreamProbe.Close)

	active, err := s.Store.CreateModelProfile(ctx, store.ModelProfileInput{
		Name:           "external-active-profile",
		Provider:       "openai",
		BaseURL:        upstreamProbe.URL + "/v1",
		Model:          "glm-5.3-db-v1",
		APIKey:         "sk-db-real-secret-v1-must-not-enter-worker",
		TimeoutSeconds: 90,
		Enabled:        true,
		IsActive:       true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. 默认无模型隔离容器模式：即使数据库已有生效配置，也必须拒绝模型调用。
	s.ForceGatewayLLM = true
	s.LLM = nil
	s.ModelName = ""
	client, modelName, profileID, err := s.resolveScanLLM(ctx)
	if err == nil || client != nil || modelName != "" || profileID != "" {
		t.Fatalf("默认无模型隔离模式应拒绝模型调用，实际 client=%v model=%q profile=%q err=%v",
			client, modelName, profileID, err)
	}

	// 2. 内网网关模式：启动真实 modelproxy（同时接入 ActiveModelProfile 与 GetModelProfile），
	//    Worker 仅通过 GET /v1/active-model 获取非敏感元信息与版本指纹。
	toUpstream := func(p store.ModelProfile) modelproxy.Upstream {
		return modelproxy.Upstream{
			ProfileID: p.ID,
			BaseURL:   p.BaseURL,
			APIKey:    p.APIKey,
			Model:     p.Model,
			Timeout:   time.Duration(p.TimeoutSeconds) * time.Second,
		}
	}
	gwHandler, err := modelproxy.NewHandler(modelproxy.Config{
		GatewayToken: "internal-gw-token",
		ResolveUpstream: func(rctx context.Context) (modelproxy.Upstream, error) {
			p, err := s.Store.ActiveModelProfile(rctx)
			if err != nil || p == nil {
				return modelproxy.Upstream{}, errors.New("no active profile")
			}
			return toUpstream(*p), nil
		},
		ResolveProfile: func(rctx context.Context, id string) (modelproxy.Upstream, error) {
			p, err := s.Store.GetModelProfile(rctx, id)
			if err != nil {
				return modelproxy.Upstream{}, err
			}
			return toUpstream(p), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	gwSrv := httptest.NewServer(gwHandler)
	t.Cleanup(gwSrv.Close)

	gwCfg := config.LLMConfig{
		BaseURL: gwSrv.URL + "/v1",
		APIKey:  "internal-gw-token",
		Model:   "gateway",
		Timeout: 10,
	}
	s.LLMConfig = gwCfg
	s.LLM = llm.New(gwCfg)
	s.ForceGatewayLLM = true

	resolvedClient, resolvedModel, resolvedProfileID, err := s.resolveScanLLM(ctx)
	if err != nil || resolvedClient == nil {
		t.Fatalf("网关模式解析非敏感元信息失败: client=%v err=%v", resolvedClient, err)
	}
	if resolvedModel != "glm-5.3-db-v1" || resolvedProfileID != active.ID {
		t.Fatalf("期望绑定数据库生效模型元信息，实际 model=%q profileID=%q wantProfile=%q",
			resolvedModel, resolvedProfileID, active.ID)
	}

	// 3. 回归验证：管理员在授权与发送之间，保留同一 profile_id 通过 UpdateModelProfile 修改模型/密钥/地址；
	//    使用先前授权绑定的 resolvedClient 发送必须被网关 409 Conflict 阻止，上游收到 0 次转发。
	if _, err := s.Store.UpdateModelProfile(ctx, active.ID, store.ModelProfileInput{
		Name:           active.Name,
		Provider:       active.Provider,
		BaseURL:        upstreamProbe.URL + "/v2",
		Model:          "glm-5.3-db-v2-edited",
		APIKey:         "sk-db-real-secret-v2-rotated",
		TimeoutSeconds: 90,
		Enabled:        true,
		IsActive:       true,
	}); err != nil {
		t.Fatal(err)
	}

	_, err = resolvedClient.ChatTurns(ctx, []llm.Turn{
		{Role: "system", Content: "instruction"}, {Role: "user", Content: "materials"},
	}, 0)
	var apiErr *llm.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("同编号配置内容更新后，旧绑定客户端必须被网关 409 停止转发，实际 err=%v", err)
	}
	if hits := upstreamHits.Load(); hits != 0 {
		t.Fatalf("版本不一致时绝不能向上游发起任何转发请求，实际 %d 次", hits)
	}

	// 重新解析后取得更新后的新模型名与新版本指纹（同一 profile_id）。
	_, refreshedModel, refreshedProfileID, err := s.resolveScanLLM(ctx)
	if err != nil || refreshedModel != "glm-5.3-db-v2-edited" || refreshedProfileID != active.ID {
		t.Fatalf("重新解析应返回同一 profile_id 的新模型名，实际 model=%q profileID=%q err=%v",
			refreshedModel, refreshedProfileID, err)
	}

	// 4. 验证迁移 032 的 PostgreSQL 最小权限角色 minisca_worker_role 物理阻断 model_profiles 查询，
	//    同时允许正常写入含 model_profile_id 外键的 model_calls 记录。
	archive := writeProbeArchive(t, "00-denied.go")
	imported, err := s.ImportTask(ctx, archive, ScanInput{Goal: "worker role privilege check"})
	if err != nil {
		t.Fatal(err)
	}

	tx, err := s.Store.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SET LOCAL ROLE minisca_worker_role`); err != nil {
		t.Fatalf("切换到 minisca_worker_role 失败: %v", err)
	}
	var leaked string
	err = tx.QueryRow(ctx, `SELECT api_key FROM model_profiles LIMIT 1`).Scan(&leaked)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("minisca_worker_role 读取 model_profiles.api_key 必须被 PostgreSQL 拒绝 (42501)，实际 err=%v leaked=%q", err, leaked)
	}
	_ = tx.Rollback(ctx)

	tx2, err := s.Store.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx2.Rollback(ctx)
	if _, err := tx2.Exec(ctx, `SET LOCAL ROLE minisca_worker_role`); err != nil {
		t.Fatal(err)
	}
	gate := modelgate.New(s.Store.Pool())
	dec, err := gate.AuthorizeTx(ctx, tx2, imported.Task.ID, "", "worker-role-req-1", "verify", 32, resolvedModel, resolvedProfileID)
	if err != nil || dec.CallID == "" {
		t.Fatalf("minisca_worker_role 写入含 model_profile_id 的 model_calls 应成功: dec=%+v err=%v", dec, err)
	}
	var savedModel, savedProfile string
	if err := tx2.QueryRow(ctx, `SELECT model_name, model_profile_id::text FROM model_calls WHERE call_id = $1::uuid`, dec.CallID).Scan(&savedModel, &savedProfile); err != nil {
		t.Fatal(err)
	}
	if savedModel != "glm-5.3-db-v1" || savedProfile != active.ID {
		t.Fatalf("账本未绑定生效模型元信息: model=%q profile=%q", savedModel, savedProfile)
	}
}
