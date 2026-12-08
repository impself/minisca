package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// AgentSession 是通用 Agent 会话，与源码审查任务相互独立。
type AgentSession struct {
	ID             string    `json:"id"`
	Title          string    `json:"title"`
	ProjectID      *string   `json:"project_id,omitzero"`
	ModelProfileID *string   `json:"model_profile_id,omitzero"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// AgentMessage 是已保存的一条会话消息。seq 供 SSE 从断点续传。
type AgentMessage struct {
	ID        string    `json:"id"`
	Seq       int64     `json:"seq"`
	SessionID string    `json:"session_id"`
	Role      string    `json:"role"`
	Content   string    `json:"content"`
	Reasoning string    `json:"reasoning,omitzero"`
	Status    string    `json:"status"`
	RequestID string    `json:"-"`
	CallID    *string   `json:"call_id,omitzero"`
	CreatedAt time.Time `json:"created_at"`
}

// AgentModelCall 是通用会话的模型调用账本条目，统计口径与审查账本一致：
// usage 未知时字段为空，不伪造为 0。
type AgentModelCall struct {
	ID               string    `json:"call_id"`
	Status           string    `json:"status"`
	Purpose          string    `json:"purpose"`
	PromptTokens     *int      `json:"prompt_tokens,omitzero"`
	CompletionTokens *int      `json:"completion_tokens,omitzero"`
	CreatedAt        time.Time `json:"created_at"`
}

var (
	ErrAgentSessionNotFound  = errors.New("agent session not found")
	ErrAgentMessageNotFound  = errors.New("agent message not found")
	ErrDuplicateAgentRequest = errors.New("duplicate agent request")
)

const agentMessageColumns = `id::text, seq, session_id::text, role, content, reasoning, status, request_id, call_id::text, created_at`

// scanAgentMessage 用调用方的操作名 op 包装 Scan 错误。
func scanAgentMessage(row interface {
	Scan(dest ...any) error
}, op string) (AgentMessage, error) {
	var m AgentMessage
	if err := row.Scan(&m.ID, &m.Seq, &m.SessionID, &m.Role, &m.Content,
		&m.Reasoning, &m.Status, &m.RequestID, &m.CallID, &m.CreatedAt); err != nil {
		return AgentMessage{}, fmt.Errorf("%s: %w", op, err)
	}
	return m, nil
}

// scanAgentSession 返回会话 6 列的扫描结果；Scan 错误原样返回，
// 由调用方按各自的操作名包装。
func scanAgentSession(row interface {
	Scan(dest ...any) error
}) (AgentSession, error) {
	var session AgentSession
	err := row.Scan(&session.ID, &session.Title, &session.ProjectID, &session.ModelProfileID,
		&session.CreatedAt, &session.UpdatedAt)
	return session, err
}

// CreateAgentSession 新建一条空会话；标题在首条用户消息落库时生成。
// projectID 为 nil 时归属个人，否则挂在对应项目下。
func (s *Store) CreateAgentSession(ctx context.Context, projectID *string) (AgentSession, error) {
	session, err := scanAgentSession(s.pool.QueryRow(ctx,
		`INSERT INTO agent_sessions (project_id) VALUES ($1::uuid)
		 RETURNING id::text, title, project_id::text, model_profile_id::text, created_at, updated_at`,
		projectID,
	))
	if err != nil {
		return AgentSession{}, fmt.Errorf("create agent session: %w", err)
	}
	return session, nil
}

// GetAgentSession 读取单条会话；不存在返回 ErrAgentSessionNotFound。
func (s *Store) GetAgentSession(ctx context.Context, id string) (AgentSession, error) {
	session, err := scanAgentSession(s.pool.QueryRow(ctx,
		`SELECT id::text, title, project_id::text, model_profile_id::text, created_at, updated_at
		 FROM agent_sessions WHERE id=$1::uuid`, id,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentSession{}, fmt.Errorf("%w: %s", ErrAgentSessionNotFound, id)
	}
	if err != nil {
		return AgentSession{}, fmt.Errorf("get agent session %s: %w", id, err)
	}
	return session, nil
}

// ListAgentSessions 按标题字面匹配分页返回会话，供侧栏搜索与加载更多。
func (s *Store) ListAgentSessions(ctx context.Context, limit, offset int, query string) ([]AgentSession, int, error) {
	args := []any{limit, offset}
	filter := "TRUE"
	if query != "" {
		args = append(args, likePattern(query))
		filter = `title ILIKE $%d::text ESCAPE '\'`
	}
	var total int
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM agent_sessions WHERE `+likeFilter(filter, 1), args[2:]...,
	).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count agent sessions: %w", err)
	}
	if offset >= total {
		return []AgentSession{}, total, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id::text, title, project_id::text, model_profile_id::text, created_at, updated_at
		 FROM agent_sessions WHERE `+likeFilter(filter, 3)+
			` ORDER BY updated_at DESC, id DESC LIMIT $1 OFFSET $2`, args...,
	)
	if err != nil {
		return nil, 0, fmt.Errorf("list agent sessions: %w", err)
	}
	defer rows.Close()
	sessions := []AgentSession{}
	for rows.Next() {
		session, err := scanAgentSession(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan agent session: %w", err)
		}
		sessions = append(sessions, session)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list agent sessions: %w", err)
	}
	return sessions, total, nil
}

// AgentMessages 返回会话最后 limit 条消息，按 seq 升序。
func (s *Store) AgentMessages(ctx context.Context, sessionID string, limit int) ([]AgentMessage, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+agentMessageColumns+` FROM (
			SELECT * FROM agent_messages WHERE session_id=$1::uuid ORDER BY seq DESC LIMIT $2
		) recent ORDER BY seq`, sessionID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list messages of %s: %w", sessionID, err)
	}
	defer rows.Close()
	messages := []AgentMessage{}
	for rows.Next() {
		m, err := scanAgentMessage(rows, "scan agent message")
		if err != nil {
			return nil, err
		}
		messages = append(messages, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list messages of %s: %w", sessionID, err)
	}
	return messages, nil
}

// AgentMessagesAfter 读取 seq 之后已提交的消息，供 SSE 续传。
func (s *Store) AgentMessagesAfter(ctx context.Context, sessionID string, after int64, limit int) ([]AgentMessage, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+agentMessageColumns+` FROM agent_messages
		 WHERE session_id=$1::uuid AND seq>$2 ORDER BY seq LIMIT $3`, sessionID, after, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list messages after %d: %w", after, err)
	}
	defer rows.Close()
	messages := []AgentMessage{}
	for rows.Next() {
		m, err := scanAgentMessage(rows, "scan agent message")
		if err != nil {
			return nil, err
		}
		messages = append(messages, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list messages after %d: %w", after, err)
	}
	return messages, nil
}

// AgentMessageByRequest 按提交键查找消息。重复提交只回读已保存结果，
// 不重复询问模型。
func (s *Store) AgentMessageByRequest(ctx context.Context, sessionID, requestID, role string) (AgentMessage, error) {
	m, err := scanAgentMessage(s.pool.QueryRow(ctx,
		`SELECT `+agentMessageColumns+` FROM agent_messages
		 WHERE session_id=$1::uuid AND request_id=$2 AND role=$3`, sessionID, requestID, role,
	), "find agent message")
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentMessage{}, fmt.Errorf("%w: request %s", ErrAgentMessageNotFound, requestID)
	}
	if err != nil {
		return AgentMessage{}, err
	}
	return m, nil
}

// StartAgentCall 同时保存用户消息和调用记录。空 call_id 表示重复提交。
func (s *Store) StartAgentCall(ctx context.Context, sessionID, content, requestID string) (string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if err := lockAgentSession(ctx, tx, sessionID); err != nil {
		return "", err
	}
	tag, err := tx.Exec(ctx,
		`INSERT INTO agent_messages (session_id, role, content, status, request_id)
		 VALUES ($1::uuid, 'user', $2, 'completed', $3)
		 ON CONFLICT (session_id, request_id) WHERE role = 'user' DO NOTHING`, sessionID, content, requestID)
	if err != nil {
		return "", fmt.Errorf("insert agent user message: %w", err)
	}
	if tag.RowsAffected() == 0 {
		var previous string
		if err := tx.QueryRow(ctx, `SELECT content FROM agent_messages
			WHERE session_id=$1::uuid AND request_id=$2 AND role='user'`, sessionID, requestID).Scan(&previous); err != nil {
			return "", err
		}
		if previous != content {
			return "", ErrDuplicateAgentRequest
		}
		return "", nil
	}
	// 每个会话同一时刻至多一条回复在生成：取消登记、流式输出与保存都按
	// 「会话 → 单条调用」管理，第二条请求在事务内拒绝，用户消息随之回滚。
	var generating bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM agent_model_calls WHERE session_id=$1::uuid AND status='authorized'
	)`, sessionID).Scan(&generating); err != nil {
		return "", err
	}
	if generating {
		return "", ErrAgentSessionGenerating
	}
	if _, err := tx.Exec(ctx,
		`UPDATE agent_sessions SET title=left($2, 60), updated_at=now()
		 WHERE id=$1::uuid AND title=''`, sessionID, content,
	); err != nil {
		return "", fmt.Errorf("update agent session title: %w", err)
	}
	var callID string
	if err := tx.QueryRow(ctx,
		`INSERT INTO agent_model_calls (session_id, request_id, purpose, status)
		 VALUES ($1::uuid, $2, 'chat', 'authorized') RETURNING call_id::text`,
		sessionID, requestID,
	).Scan(&callID); err != nil {
		return "", fmt.Errorf("authorize agent model call: %w", err)
	}
	if _, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, agentEventsChannel, sessionID); err != nil {
		return "", fmt.Errorf("notify agent session %s: %w", sessionID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return callID, nil
}

// FinishAgentCall 在同一个数据库事务内结算调用、保存助手回复并通知 SSE 订阅者。
func (s *Store) FinishAgentCall(ctx context.Context, callID, status, content, reasoning string, promptTokens, completionTokens *int) (AgentMessage, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return AgentMessage{}, err
	}
	defer tx.Rollback(ctx)
	var m AgentMessage
	err = tx.QueryRow(ctx, `
		WITH call AS (
			UPDATE agent_model_calls SET status=$2, prompt_tokens=$3, completion_tokens=$4
			WHERE call_id=$1::uuid AND status='authorized'
			RETURNING call_id, session_id, request_id
		)
		INSERT INTO agent_messages (session_id, role, content, reasoning, status, request_id, call_id)
		SELECT session_id, 'assistant', $5, $6,
			CASE WHEN $2 = 'completed' THEN 'completed' ELSE 'failed' END, request_id, call_id
		FROM call RETURNING `+agentMessageColumns,
		callID, status, promptTokens, completionTokens, content, reasoning,
	).Scan(&m.ID, &m.Seq, &m.SessionID, &m.Role, &m.Content,
		&m.Reasoning, &m.Status, &m.RequestID, &m.CallID, &m.CreatedAt)
	if err != nil {
		return AgentMessage{}, fmt.Errorf("finish agent model call %s: %w", callID, err)
	}
	if _, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, agentEventsChannel, m.SessionID); err != nil {
		return AgentMessage{}, fmt.Errorf("notify agent message %s: %w", m.SessionID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return AgentMessage{}, err
	}
	return m, nil
}

// AgentModelCalls 返回会话的调用账本，按时间升序。
func (s *Store) AgentModelCalls(ctx context.Context, sessionID string, limit int) ([]AgentModelCall, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT call_id::text, status, purpose, prompt_tokens, completion_tokens, created_at
		 FROM (SELECT * FROM agent_model_calls WHERE session_id=$1::uuid ORDER BY created_at DESC LIMIT $2) recent
		 ORDER BY created_at`, sessionID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list agent model calls: %w", err)
	}
	defer rows.Close()
	calls := []AgentModelCall{}
	for rows.Next() {
		var call AgentModelCall
		if err := rows.Scan(&call.ID, &call.Status, &call.Purpose, &call.PromptTokens,
			&call.CompletionTokens, &call.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan agent model call: %w", err)
		}
		calls = append(calls, call)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list agent model calls: %w", err)
	}
	return calls, nil
}

var ErrAgentSessionBusy = errors.New("agent session has pending calls")

// ErrAgentSessionGenerating 表示该会话已有一条回复在生成中，新的请求须
// 等它保存完成后才能受理。
var ErrAgentSessionGenerating = errors.New("agent session is generating a reply")

// DeleteAgentSession 删除已结束的会话内容，保留调用账本。
func (s *Store) DeleteAgentSession(ctx context.Context, id string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := lockAgentSession(ctx, tx, id); err != nil {
		return err
	}
	var pending bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM agent_model_calls WHERE session_id=$1::uuid AND status='authorized'
	)`, id).Scan(&pending); err != nil {
		return err
	}
	if pending {
		return ErrAgentSessionBusy
	}
	if _, err := tx.Exec(ctx, `DELETE FROM agent_sessions WHERE id=$1::uuid`, id); err != nil {
		return fmt.Errorf("delete agent session %s: %w", id, err)
	}
	return tx.Commit(ctx)
}

func lockAgentSession(ctx context.Context, tx pgx.Tx, id string) error {
	var exists bool
	err := tx.QueryRow(ctx, `SELECT true FROM agent_sessions WHERE id=$1::uuid FOR UPDATE`, id).Scan(&exists)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: %s", ErrAgentSessionNotFound, id)
	}
	return err
}

// RecoverInterruptedAgentCalls 记录重启前未结算的请求，不重新发送。
func (s *Store) RecoverInterruptedAgentCalls(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `
		WITH calls AS (
			UPDATE agent_model_calls SET status='unknown' WHERE status='authorized'
			RETURNING call_id, session_id, request_id
		)
		INSERT INTO agent_messages (session_id, role, content, status, request_id, call_id)
		SELECT session_id, 'assistant', '服务中断，模型结果未知。', 'failed', request_id, call_id
		FROM calls`)
	return err
}
