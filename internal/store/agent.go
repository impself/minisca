package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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

const agentMessageColumns = `id::text, seq, session_id::text, role, content, status, request_id, call_id::text, created_at`

func scanAgentMessage(rows pgx.Rows) (AgentMessage, error) {
	var m AgentMessage
	if err := rows.Scan(&m.ID, &m.Seq, &m.SessionID, &m.Role, &m.Content,
		&m.Status, &m.RequestID, &m.CallID, &m.CreatedAt); err != nil {
		return AgentMessage{}, fmt.Errorf("scan agent message: %w", err)
	}
	return m, nil
}

// CreateAgentSession 新建一条空会话；标题在首条用户消息落库时生成。
// projectID 为 nil 时归属个人，否则挂在对应项目下。
func (s *Store) CreateAgentSession(ctx context.Context, projectID *string) (AgentSession, error) {
	var session AgentSession
	err := s.pool.QueryRow(ctx,
		`INSERT INTO agent_sessions (project_id) VALUES ($1::uuid)
		 RETURNING id::text, title, project_id::text, model_profile_id::text, created_at, updated_at`,
		projectID,
	).Scan(&session.ID, &session.Title, &session.ProjectID, &session.ModelProfileID,
		&session.CreatedAt, &session.UpdatedAt)
	if err != nil {
		return AgentSession{}, fmt.Errorf("create agent session: %w", err)
	}
	return session, nil
}

// GetAgentSession 读取单条会话；不存在返回 ErrAgentSessionNotFound。
func (s *Store) GetAgentSession(ctx context.Context, id string) (AgentSession, error) {
	var session AgentSession
	err := s.pool.QueryRow(ctx,
		`SELECT id::text, title, project_id::text, model_profile_id::text, created_at, updated_at
		 FROM agent_sessions WHERE id=$1::uuid`, id,
	).Scan(&session.ID, &session.Title, &session.ProjectID, &session.ModelProfileID,
		&session.CreatedAt, &session.UpdatedAt)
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
		escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(query)
		args = append(args, "%"+escaped+"%")
		filter = `title ILIKE $%d::text ESCAPE '\'`
	}
	condition := func(index int) string {
		if filter == "TRUE" {
			return filter
		}
		return fmt.Sprintf(filter, index)
	}
	var total int
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM agent_sessions WHERE `+condition(1), args[2:]...,
	).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count agent sessions: %w", err)
	}
	if offset >= total {
		return []AgentSession{}, total, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id::text, title, project_id::text, model_profile_id::text, created_at, updated_at
		 FROM agent_sessions WHERE `+condition(3)+
			` ORDER BY updated_at DESC, id DESC LIMIT $1 OFFSET $2`, args...,
	)
	if err != nil {
		return nil, 0, fmt.Errorf("list agent sessions: %w", err)
	}
	defer rows.Close()
	sessions := []AgentSession{}
	for rows.Next() {
		var session AgentSession
		if err := rows.Scan(&session.ID, &session.Title, &session.ProjectID,
			&session.ModelProfileID, &session.CreatedAt, &session.UpdatedAt); err != nil {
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
		m, err := scanAgentMessage(rows)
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
		m, err := scanAgentMessage(rows)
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
	var m AgentMessage
	err := s.pool.QueryRow(ctx,
		`SELECT `+agentMessageColumns+` FROM agent_messages
		 WHERE session_id=$1::uuid AND request_id=$2 AND role=$3`, sessionID, requestID, role,
	).Scan(&m.ID, &m.Seq, &m.SessionID, &m.Role, &m.Content,
		&m.Status, &m.RequestID, &m.CallID, &m.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentMessage{}, fmt.Errorf("%w: request %s", ErrAgentMessageNotFound, requestID)
	}
	if err != nil {
		return AgentMessage{}, fmt.Errorf("find agent message: %w", err)
	}
	return m, nil
}

// InsertAgentUserMessage 落库用户消息并生成会话标题。request_id 冲突时
// inserted=false，调用方按重复提交回读原结果，不新建消息。
func (s *Store) InsertAgentUserMessage(ctx context.Context, sessionID, content, requestID string) (AgentMessage, bool, error) {
	var m AgentMessage
	err := s.pool.QueryRow(ctx,
		`INSERT INTO agent_messages (session_id, role, content, status, request_id)
		 VALUES ($1::uuid, 'user', $2, 'completed', $3)
		 ON CONFLICT (session_id, request_id) WHERE role = 'user' DO NOTHING
		 RETURNING `+agentMessageColumns, sessionID, content, requestID,
	).Scan(&m.ID, &m.Seq, &m.SessionID, &m.Role, &m.Content,
		&m.Status, &m.RequestID, &m.CallID, &m.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentMessage{}, false, nil
	}
	if err != nil {
		return AgentMessage{}, false, fmt.Errorf("insert agent user message: %w", err)
	}
	if _, err := s.pool.Exec(ctx,
		`UPDATE agent_sessions SET title=left($2, 60), updated_at=now()
		 WHERE id=$1::uuid AND title=''`, sessionID, content,
	); err != nil {
		return AgentMessage{}, false, fmt.Errorf("update agent session title: %w", err)
	}
	return m, true, nil
}

// InsertAgentAssistantMessage 保存一次模型请求的结果或明确失败。
func (s *Store) InsertAgentAssistantMessage(ctx context.Context, sessionID, content, status, requestID string, callID *string) (AgentMessage, error) {
	var m AgentMessage
	err := s.pool.QueryRow(ctx,
		`INSERT INTO agent_messages (session_id, role, content, status, request_id, call_id)
		 VALUES ($1::uuid, 'assistant', $2, $3, $4, $5::uuid)
		 RETURNING `+agentMessageColumns, sessionID, content, status, requestID, callID,
	).Scan(&m.ID, &m.Seq, &m.SessionID, &m.Role, &m.Content,
		&m.Status, &m.RequestID, &m.CallID, &m.CreatedAt)
	if err != nil {
		return AgentMessage{}, fmt.Errorf("insert agent assistant message: %w", err)
	}
	return m, nil
}

// AuthorizeAgentCall 登记一次模型请求并返回 call_id。同一会话内重复
// request_id 返回原编号并报 ErrDuplicateAgentRequest。
func (s *Store) AuthorizeAgentCall(ctx context.Context, sessionID, requestID string) (string, error) {
	var previous string
	err := s.pool.QueryRow(ctx,
		`SELECT call_id::text FROM agent_model_calls WHERE session_id=$1::uuid AND request_id=$2`,
		sessionID, requestID,
	).Scan(&previous)
	if err == nil {
		return previous, fmt.Errorf("%w: %s", ErrDuplicateAgentRequest, previous)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("check agent model request: %w", err)
	}
	var callID string
	err = s.pool.QueryRow(ctx,
		`INSERT INTO agent_model_calls (session_id, request_id, purpose, status)
		 VALUES ($1::uuid, $2, 'chat', 'authorized') RETURNING call_id::text`,
		sessionID, requestID,
	).Scan(&callID)
	if err == nil {
		return callID, nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		if qerr := s.pool.QueryRow(ctx,
			`SELECT call_id::text FROM agent_model_calls WHERE session_id=$1::uuid AND request_id=$2`,
			sessionID, requestID,
		).Scan(&previous); qerr == nil {
			return previous, fmt.Errorf("%w: %s", ErrDuplicateAgentRequest, previous)
		}
	}
	return "", fmt.Errorf("authorize agent model call: %w", err)
}

// CompleteAgentCall 结算一次调用的 token 用量。
func (s *Store) CompleteAgentCall(ctx context.Context, callID string, promptTokens, completionTokens *int) error {
	return s.finishAgentCall(ctx, callID, "completed", promptTokens, completionTokens)
}

// FinishAgentCall 把调用记为 failed/unknown/denied，保留原编号不重发。
func (s *Store) FinishAgentCall(ctx context.Context, callID, status string) error {
	return s.finishAgentCall(ctx, callID, status, nil, nil)
}

func (s *Store) finishAgentCall(ctx context.Context, callID, status string, promptTokens, completionTokens *int) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE agent_model_calls SET status=$2,
		 prompt_tokens=COALESCE($3, prompt_tokens), completion_tokens=COALESCE($4, completion_tokens)
		 WHERE call_id=$1::uuid AND status='authorized'`,
		callID, status, promptTokens, completionTokens,
	)
	if err != nil {
		return fmt.Errorf("finish agent model call %s: %w", callID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("agent model call %s not in authorized state", callID)
	}
	return nil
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
