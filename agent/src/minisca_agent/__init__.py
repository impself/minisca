"""MiniSCA 在线 Agent。

经 Go WorkerHost 的双向 JSONL 协议执行源码审查调查：
工具与模型请求一律转交 Go，本进程不访问数据库、不持有供应商密钥。
"""

PROTOCOL_VERSION = "1"
AGENT_VERSION = "0.1.0"
