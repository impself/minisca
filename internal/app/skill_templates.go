package app

import "errors"

var (
	// ErrFindingNotConfirmed 表示漏洞候选尚未经人工确认为 verdict=confirmed，不得生成技能草稿。
	ErrFindingNotConfirmed = errors.New("finding is not human-confirmed")
	// ErrInvalidSkillCategory 表示请求的预设漏洞模板类别不存在。
	ErrInvalidSkillCategory = errors.New("invalid skill template category")
)

type skillTemplate struct {
	Category    string
	Label       string
	Slug        string
	Title       string
	Description string
	IconKey     string
	BaseTags    []string
	Keywords    []string
	Steps       []string
	Exclusions  []string
}

// 预定义闭合漏洞核查模板表：草稿正文完全来源于此常量表与受控技术栈标签，绝不拼接报告原文。
var skillTemplates = []skillTemplate{
	{
		Category:    "authz",
		Label:       "越权与访问控制缺失",
		Slug:        "authz-access-control-check",
		Title:       "越权与访问控制核查",
		Description: "核查受保护入口的角色鉴权、对象归属校验与默认拒绝策略，定位水平或垂直越权风险。",
		IconKey:     "auth",
		BaseTags:    []string{"authz", "access-control"},
		Keywords:    []string{"idor", "authz", "authorization", "permission", "rbac", "privilege", "access control", "越权", "权限", "鉴权", "未授权", "归属校验", "cwe-639", "cwe-862", "cwe-863"},
		Steps: []string{
			"枚举全部对外接口、路由挂载与管理命令入口，确认是否统一经过认证与权限中间件。",
			"追踪按资源标识符（如 ID、路径参数、查询参数）读写数据的处理链，确认是否校验当前主体对目标对象的所有权或租户边界。",
			"核对批处理、导出、删除与状态变更分支是否存在绕过角色检查的捷径或默认放行逻辑。",
			"结合调用链确认鉴权失败时是否立即中止执行，避免后续副作用继续发生。",
		},
		Exclusions: []string{
			"已在上游统一中间件或网关完成强制鉴权与主体注入，且处理函数严格校验对象归属或租户标识。",
			"明确设计为公开只读资源，且仅暴露非敏感公开字段、不接受写操作或敏感标识查询。",
			"仅在测试桩或不可达的死代码路径中出现，未注册到实际对外入口。",
		},
	},
	{
		Category:    "authn",
		Label:       "认证与会话校验缺陷",
		Slug:        "authn-session-check",
		Title:       "认证与会话安全核查",
		Description: "核查登录认证、令牌签名校验、会话失效与凭据比对逻辑，防止认证绕过与会话劫持。",
		IconKey:     "auth",
		BaseTags:    []string{"authn", "session"},
		Keywords:    []string{"jwt", "token", "session", "login", "oauth", "cookie", "password", "authentication", "认证", "登录", "令牌", "会话", "签名校验", "cwe-287", "cwe-347"},
		Steps: []string{
			"定位登录、令牌签发、令牌解析与会话恢复入口，检查是否强制验证签名算法与密钥来源。",
			"核对令牌有效期、签发者、受众声明及注销/吊销机制是否完整生效，防止过期或被吊销令牌继续使用。",
			"检查密码或令牌比对是否采用常量时间比较，以及失败重试与口令重置流程是否可被绕过。",
			"核对 Cookie 安全属性与认证上下文在跨请求传递时是否避免全局共享或污染。",
		},
		Exclusions: []string{
			"令牌校验明确限定算法白名单并验证签名、过期时间与主体声明，不接受未签名或弱算法令牌。",
			"认证失败路径返回统一拒绝响应，不泄露有效凭据或跳过后续受保护逻辑。",
		},
	},
	{
		Category:    "sqli",
		Label:       "SQL 注入与不安全查询拼接",
		Slug:        "sql-injection-check",
		Title:       "SQL 注入与查询构造核查",
		Description: "核查数据库查询的参数化绑定与动态标识符白名单，识别字符串拼接导致的 SQL 注入。",
		IconKey:     "inject",
		BaseTags:    []string{"sqli", "injection"},
		Keywords:    []string{"sqli", "sql injection", "sql注入", "sql 注入", "查询拼接", "cwe-89"},
		Steps: []string{
			"定位所有数据库查询执行点（原生 SQL、ORM Raw/Exec、动态排序与过滤构造）。",
			"沿数据流向上追溯外部输入是否直接通过字符串拼接或格式化进入 SQL 语句，而非使用占位符参数绑定。",
			"核对表名、列名、排序方向等无法参数化的动态片段是否仅来源于严格枚举白名单。",
			"确认批处理查询、搜索条件与报表导出路径均遵守同一参数化约束。",
		},
		Exclusions: []string{
			"所有外部输入均通过预编译参数占位符传入，SQL 模板本身为静态常量。",
			"动态排序或过滤字段经过闭合枚举白名单映射为固定字面量，用户输入无法直接拼入语句。",
		},
	},
	{
		Category:    "cmdi",
		Label:       "命令注入与外部进程调用",
		Slug:        "command-injection-check",
		Title:       "命令注入与子进程调用核查",
		Description: "核查系统命令执行与子进程参数传递，识别 Shell 拼接及参数注入风险。",
		IconKey:     "inject",
		BaseTags:    []string{"cmdi", "injection"},
		Keywords:    []string{"command injection", "cmd injection", "os.system", "subprocess", "shell=true", "exec.command", "命令注入", "命令执行", "cwe-78"},
		Steps: []string{
			"检索全部子进程创建、Shell 调用与脚本执行点，优先排查经由 Shell 解释器拼接命令字符串的调用。",
			"追踪可控输入是否进入可执行文件名、参数列表或环境变量，确认是否存在标志参数注入（如以短横线开头的选项）。",
			"核对允许调用的外部程序与参数格式是否经过严格白名单校验与定界分隔（如 `--`）。",
		},
		Exclusions: []string{
			"不经 Shell 解析、以固定可执行路径与参数数组调用，且所有外部输入均经严格字符集/枚举校验并阻断选项注入。",
			"外部输入未进入命令名、参数或环境变量，调用参数完全为静态常量。",
		},
	},
	{
		Category:    "path_traversal",
		Label:       "路径穿越与受限文件读写",
		Slug:        "path-traversal-file-access-check",
		Title:       "路径穿越与文件访问边界核查",
		Description: "核查文件路径拼接、归档解压与只读目录边界，防止目录穿越和任意文件读写。",
		IconKey:     "inject",
		BaseTags:    []string{"path-traversal", "file-access"},
		Keywords:    []string{"path traversal", "directory traversal", "zip slip", "arbitrary file", "路径穿越", "目录穿越", "任意文件", "文件读取", "cwe-22"},
		Steps: []string{
			"定位文件打开、下载、上传保存与压缩包解压入口，确认外部输入如何映射到文件系统路径。",
			"检查路径规范化、前缀边界校验与根目录限定机制（如根目录句柄或严格相对路径校验），防止 `..`、绝对路径或路径分隔符绕过。",
			"核对压缩包解压与文件遍历是否显式拒绝符号链接、硬链接或指向基目录外的条目。",
		},
		Exclusions: []string{
			"通过受限根目录打开接口或规范化后严格校验位于允许基目录内，并显式拒绝绝对路径、父级跳转与符号链接。",
			"文件名仅作为不透明键在映射表或数据库中查找，实际文件路径不来源于用户输入。",
		},
	},
	{
		Category:    "ssrf",
		Label:       "服务端请求伪造（SSRF）",
		Slug:        "ssrf-outbound-request-check",
		Title:       "服务端出站请求与 SSRF 核查",
		Description: "核查服务端发起 HTTP/网络请求时的目标地址校验、协议限制、重定向与内网隔离。",
		IconKey:     "inject",
		BaseTags:    []string{"ssrf", "network"},
		Keywords:    []string{"ssrf", "server-side request", "metadata", "169.254.169.254", "服务端请求伪造", "内网探测", "出站请求", "cwe-918"},
		Steps: []string{
			"定位所有服务端主动发起网络请求的客户端与回调入口（如 Webhook、远程抓取、代理转发）。",
			"检查目标 URL 是否限制为允许的协议（如仅 http/https），并校验解析后的真实目标 IP，阻断环回、链路本地、云元数据与私网网段。",
			"核对 HTTP 重定向处理与 DNS 重绑定防护，确认每次跳转或建连拨号阶段均重新执行地址校验。",
		},
		Exclusions: []string{
			"目标主机限定在静态配置的受信任域名/地址白名单内，且禁用跨目标重定向或在拨号阶段强制校验解析 IP。",
			"请求地址完全由受信任服务端配置决定，不接受外部可控主机、端口或完整 URL。",
		},
	},
	{
		Category:    "xss",
		Label:       "跨站脚本与不安全输出渲染",
		Slug:        "xss-output-rendering-check",
		Title:       "跨站脚本与输出编码核查",
		Description: "核查页面模板、富文本与链接渲染中的上下文编码与协议过滤，防范 XSS 注入。",
		IconKey:     "inject",
		BaseTags:    []string{"xss", "output-encoding"},
		Keywords:    []string{"xss", "cross-site scripting", "innerhtml", "dangerouslysetinnerhtml", "跨站脚本", "html注入", "cwe-79"},
		Steps: []string{
			"定位原始 HTML 注入、动态脚本拼接、Markdown 渲染与自定义链接渲染位置。",
			"追踪外部可控文本在模板或组件中的渲染上下文，确认是否默认关闭原始 HTML 解析并执行严格转义。",
			"核对动态 `href`/`src` 链接是否限制安全协议白名单，阻断 `javascript:` 或危险 `data:` 协议。",
		},
		Exclusions: []string{
			"输出完全经框架默认文本节点转义渲染，未启用原始 HTML 注入且链接协议已做白名单校验。",
			"内容在渲染前经过成熟白名单清洗器净化，并移除脚本、事件属性及危险协议。",
		},
	},
	{
		Category:    "secret",
		Label:       "硬编码凭据与敏感信息暴露",
		Slug:        "secret-exposure-check",
		Title:       "凭据与敏感信息暴露核查",
		Description: "核查硬编码密钥、默认口令及日志/接口响应中的凭据泄露风险。",
		IconKey:     "secret",
		BaseTags:    []string{"secret", "sensitive-data"},
		Keywords:    []string{"hardcoded", "secret", "api_key", "apikey", "private key", "credential", "leak", "硬编码", "密钥", "凭据", "敏感信息", "泄露", "cwe-798", "cwe-200"},
		Steps: []string{
			"检查配置加载、认证初始化与客户端构造位置是否存在硬编码密钥、令牌或生产回退口令。",
			"追踪密钥、会话令牌与敏感用户字段在日志输出、错误响应、序列化对象与调试接口中的流向。",
			"核对外部暴露接口是否对敏感字段做了显式脱敏或裁剪，防止通过结构体直接序列化回传。",
		},
		Exclusions: []string{
			"仅出现在单元测试夹具或示例占位符中，且生产路径强制从受控密钥源读取并拒绝空值/默认值。",
			"敏感字段在日志与响应序列化层均已明确忽略或脱敏。",
		},
	},
	{
		Category:    "deserialization",
		Label:       "不安全反序列化与动态求值",
		Slug:        "unsafe-deserialization-check",
		Title:       "不安全反序列化与动态求值核查",
		Description: "核查反序列化器与动态代码求值入口，防范不可信输入触发任意对象构造或代码执行。",
		IconKey:     "inject",
		BaseTags:    []string{"deserialization", "code-execution"},
		Keywords:    []string{"deserialize", "deserialization", "pickle", "yaml.load", "objectinputstream", "eval(", "反序列化", "动态求值", "cwe-502"},
		Steps: []string{
			"定位全部反序列化、非安全 YAML 加载、模板求值与动态表达式执行调用点。",
			"追踪输入来源是否来自外部请求、缓存、消息队列或不可信文件，确认是否改用安全数据格式或安全加载模式。",
			"若存在多态类型还原，核对是否强制实施严格类型白名单而非黑名单过滤。",
		},
		Exclusions: []string{
			"仅使用安全纯数据解析器（如标准 JSON 或安全加载模式），不构造任意类型或执行表达式。",
			"输入带有完整性签名且签名校验发生在反序列化之前，密钥受控隔离。",
		},
	},
	{
		Category:    "crypto",
		Label:       "弱加密与不安全随机数",
		Slug:        "weak-crypto-random-check",
		Title:       "加密算法与随机数安全核查",
		Description: "核查口令哈希、对称加密模式、密钥派生及安全令牌的随机源强度。",
		IconKey:     "secret",
		BaseTags:    []string{"crypto", "randomness"},
		Keywords:    []string{"md5", "sha1", "ecb", "math/rand", "weak crypto", "弱加密", "弱哈希", "随机数", "cwe-327", "cwe-328", "cwe-338"},
		Steps: []string{
			"检索口令存储、令牌生成、加密存储与签名校验所使用的算法、工作模式与随机数生成器。",
			"确认安全令牌、重置码与会话标识均使用密码学安全随机源，而非可预测伪随机数。",
			"确认口令存储使用带盐慢哈希算法，对称加密使用认证加密模式且不复用随机数/初始向量。",
		},
		Exclusions: []string{
			"弱哈希或非密码学随机数仅用于非安全用途（如缓存分片、日志采样或非防篡改校验和），不涉及认证、令牌或机密性保护。",
		},
	},
	{
		Category:    "general",
		Label:       "通用安全核查模板",
		Slug:        "general-security-audit-check",
		Title:       "通用源码安全核查",
		Description: "针对入口信任边界、输入校验、状态一致性与异常处理开展只读源码核查。",
		IconKey:     "audit",
		BaseTags:    []string{"security-audit"},
		Steps: []string{
			"先梳理外部可触达入口与信任边界，明确不可信输入进入系统的全部通道。",
			"沿关键调用链核对输入校验、访问控制、状态转换前提与边界条件是否保持一致。",
			"检查错误处理、回退分支与并发/重复提交场景是否存在跳过安全约束的路径。",
			"每项结论均须回读源码取得行范围证据，无法从源码确认的条件记入待核查项。",
		},
		Exclusions: []string{
			"受控前置校验已在统一入口或框架层强制生效，且下游不存在绕过该校验的调用路径。",
			"行为受限于不可变配置或非外部可控常量，在当前架构边界下无法触发安全影响。",
		},
	},
}

var skillTemplateByCategory = func() map[string]skillTemplate {
	m := make(map[string]skillTemplate, len(skillTemplates))
	for _, tpl := range skillTemplates {
		m[tpl.Category] = tpl
	}
	return m
}()
