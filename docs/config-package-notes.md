# minisca 配置模块学习笔记

> 基于 [internal/config/config.go](../internal/config/config.go) 的真实演化过程整理。
> 这个模块经历过一次重写和一次 code review 火刑（P1×2 + P2×3），所有教训都是真的。

## 一、这个模块解决什么问题

程序需要两组配置：

- **LLM 客户端**：base_url / api_key / model / timeout
- **数据库**：Postgres DSN

两个来源，优先级 **环境变量 > 配置文件**：

```
config.json（可选）          MINISCA_* 环境变量（可选）
        └────────┬─────────────────┘
             Config.Load()
                 │
        ResolveLLM() / ResolveDSN()   ← 合并 + 默认值 + 校验
```

## 二、五个核心设计决策（每条都是被骂过才懂的）

### 1. 缺文件 ≠ 错误

```go
b, err := os.ReadFile(p)
if errors.Is(err, fs.ErrNotExist) {
    return Config{}, nil   // ← 没有 config.json 完全合法
}
```

**为什么**：存在「纯环境变量模式」——CI 机器上没有 config.json，全部用
`MINISCA_*` 注入。如果缺文件硬报错，这个模式直接判死刑。

**反面教材**：第一版 `Load()` 缺文件就返回 error，理由是 "fail loud"。
Review 一针见血：**fail-loud 的正确位置在校验层，不在文件层**。
字段名打错 → 零值 → `ResolveLLM()` 报错列出缺什么，上游已经兜住了。

### 2. 但文件存在且写坏 = 必须报错

```go
if err := json.Unmarshal(b, &c); err != nil {
    return Config{}, fmt.Errorf("parse config %s: %w", p, err)
}
```

文件明明在却解析失败，这是真正的 typo，静默吞掉会让用户debug到天亮。
区分「没有文件」（合法）和「文件坏了」（bug）是这条的全部精髓。

### 3. 环境变量按字段覆盖，不是全有全无

```go
// 配置文件给了 base_url 和 api_key，只想用 env 覆盖 model？可以。
if v := env("MINISCA_MODEL"); v != "" {
    llm.Model = v
}
```

第一版是「三个 env 全设置才生效，否则整个用文件」——用户只想覆盖一个
字段时就得把另外两个也抄进 env，憨批逻辑。按字段覆盖：每个 env 只管自己
那格，心智模型简单。

### 4. 默认值兜底放在 Resolve 层

```go
if llm.Timeout <= 0 {
    llm.Timeout = DefaultLLMTimeoutSeconds  // 60
}
```

`Load()` 只管解析，`ResolveLLM()` 管合并/默认值/校验。
单一职责——load 层不知道什么是「合法值」，resolve 层才懂业务。

### 5. 校验错误要指路，别只说「错了」

```
llm config incomplete: missing api_key (or MINISCA_API_KEY), model (or MINISCA_MODEL)
```

错误信息同时给出**文件字段名**和**对应的 env 变量名**。
用户看到这条消息不需要翻文档就知道去哪补。

## 三、Go 语言知识点

### `errors.Is` + `fs.ErrNotExist` —— 错误匹配的正确姿势

```go
errors.Is(err, fs.ErrNotExist)   // ✅ 能匹配被包装过的错误
err == fs.ErrNotExist            // ❌ 只匹配顶层，包装一层就失效
```

`os.ReadFile` 底层返回的 error 可能被包过好几层，`==` 会漏判。
这是 Go 1.13+ errors 包的标准用法，`==` 判断 error 是历史遗留写法。

### `%w` 动词 —— 包装而不是替换

```go
fmt.Errorf("read config %s: %w", p, err)
```

`%w` 保留原始错误链，调用方还能继续 `errors.Is/As`；
用 `%v` 就把链断了，只剩一堆字符串。

### 结构体 + json tag 的命名规范

```go
type LLMConfig struct {
    BaseURL string `json:"base_url"`      // Go 驼峰，JSON 蛇形
    Timeout int    `json:"timeout_seconds"`
}
```

- Go 字段名驼峰（`BaseURL` 不是 `BaseUrl`，URL 是首字母缩写全大写）
- json tag 蛇形命名，和 env 变量 `MINISCA_BASE_URL` 风格统一
- 反例：第一版的 `TimeOut`（拼错）+ tag `llmconfig`（挤成一坨）

### `os.Getenv` 永远不返回 error

```go
func env(key string) string {
    return strings.TrimSpace(os.Getenv(key))  // 没设置 = 空串
}
```

空串即「未设置」，包一个 helper 统一 TrimSpace，
用户 `MINISCA_API_KEY= xxx ` 手滑带空格也不会炸。

## 四、测试写法（本模块用到的全部技巧）

### 1. `t.Setenv` —— 自动还原的环境变量

```go
t.Setenv("MINISCA_MODEL", "env-model")
```

测试结束自动还原，不污染其他测试。
代价：用了它的测试不能 `t.Parallel()`（环境变量是进程全局的）。

### 2. `clearLLMEnv` —— 归一化起点

测试前把包里读的所有 env 清空（`t.Setenv(k, "")`），
否则开发者 shell 里 export 过的变量会把测试搞得时灵时不灵。

### 3. `t.Chdir` —— 自动还原的工作目录（Go 1.24+）

```go
t.Chdir(t.TempDir())   // 进临时目录，测试完自动切回来
```

以前要自己 defer `os.Chdir` 还原，还容易忘。

### 4. `t.TempDir()` —— 每个测试独享的临时目录

自动创建、自动清理，跑两次内容不冲突。

### 5. 表驱动测试

```go
tests := []struct {
    name    string
    file    LLMConfig
    env     map[string]string
    want    LLMConfig
    wantErr string
}{ ... }

for _, tt := range tests {
    t.Run(tt.name, func(t *testing.T) { ... })
}
```

一个循环覆盖 7 种场景，`-run TestResolveLLM/env_overrides` 
可以单独重跑某个 case。

### 6. 契约测试 —— 把「需求」钉死

```go
// TestEnvOnlyMode：没有 config.json，全靠 env —— CI 场景
```

不测函数细节，测**产品承诺**：纯 env 模式必须能跑通。
谁改坏了这个行为，CI 立刻红。

## 五、Review 血泪教训（原话翻译版）

| 教训 | 案发现场 |
|------|----------|
| **YAGNI**：为假想的未来需求背今天的复杂度 | 从旧项目搬了 30 行 `go run` 目录检测代码，本项目根本没有「二进制旁边放 config」的场景，连测试一起删掉才对 |
| **.env 是 compose 的文件** | 应用代码读的是**进程环境变量**，不是 .env 文件。把 `MINISCA_*` 塞进 .env.example 是 category error |
| **compose 插值 `:?` vs `:`** | `${POSTGRES_PASSWORD:}` 缺省静默传空串 → postgres 报难懂的初始化错；`${POSTGRES_PASSWORD:?提示语}` → 用户直接看到「先 cp .env.example .env」 |
| **别提交本机绝对路径** | `.env.example` 里出现 `D:\desktop\...`，在别人机器上就是炸弹 |
| **错误分层**：IO 错误和校验错误处理策略不同 | 缺文件=合法状态，字段缺失=校验层报，文件损坏=IO层报 |

## 六、当前 API 速查

```go
c, err := config.Load()          // 缺文件→零值+nil；文件坏→error

llm, err := c.ResolveLLM()       // env按字段覆盖→默认timeout 60→校验必填
dsn := c.ResolveDSN()            // MINISCA_PG_DSN > 文件dsn > ""

config.Path()                    // MINISCA_CONFIG > ./config.json
```

环境变量全家福：

| 变量 | 作用 | 缺省 |
|------|------|------|
| `MINISCA_CONFIG` | 指定配置文件路径 | `./config.json` |
| `MINISCA_BASE_URL` | 覆盖 llm.base_url | 必填（或文件） |
| `MINISCA_API_KEY` | 覆盖 llm.api_key | 必填（或文件） |
| `MINISCA_MODEL` | 覆盖 llm.model | 必填（或文件） |
| `MINISCA_TIMEOUT_SECONDS` | 覆盖 llm.timeout_seconds | 60 |
| `MINISCA_PG_DSN` | 覆盖 database.dsn | 空（pgx 默认值） |

## 七、验证命令

```bash
go vet ./internal/config/
go test ./internal/config/ -count=1 -v
gofmt -l internal/config/        # 无输出=格式正确
```
