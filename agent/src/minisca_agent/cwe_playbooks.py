"""内置 CWE 判别决策树：统一 Worker / Verifier / Arbiter 的真假漏洞边界口径。

只包含高信号判别准则（真漏洞条件 / 有效防护 / 伪净化陷阱），按需加载避免上下文膨胀。
"""

import re

CWE_NUM_RE = re.compile(r"CWE[-_ ]?(\d+)", re.IGNORECASE)

PLAYBOOKS: dict[str, dict[str, str]] = {
    "CWE-89": {
        "name": "SQL Injection",
        "true_positive": "外部不可信输入经可达路径直接拼接进 SQL/HQL/JPQL 语句文本（含 Statement.execute*、拼接后传入 prepareStatement/prepareCall/createQuery/jdbcTemplate.query 或 ORDER BY/表名/列名动态拼接）。",
        "exclude_when": "使用 PreparedStatement/CallableStatement 参数占位符 `?` 并通过 setString/setInt 等绑定全部外部值（SQL 模板本身为常量）；或经强类型转换（Integer.parseInt/UUID.fromString）或严格白名单枚举；或分支经 eval_expr 验证恒为常量。",
        "traps": "ESAPI.encodeForHTML / URLDecoder / Base64 编解码还原不防 SQL 注入；仅调用 prepareStatement(concatSql) 但未用 `?` 占位符仍是真漏洞。",
    },
    "CWE-79": {
        "name": "Cross-Site Scripting (XSS)",
        "true_positive": "外部不可信输入经可达路径写入 HTML 响应（getWriter().write/print/println/format/printf、getOutputStream()、render_template_string、Markup/innerHTML）且响应可被浏览器按 HTML/JS 解析。",
        "exclude_when": "输出前经对应上下文的可靠转义（ESAPI.encodeForHTML、HtmlUtils.htmlEscape、StringEscapeUtils.escapeHtml4、OWASP Encode.forHtml、html.escape）或 Content-Type 明确固定为非 HTML（如 application/json/text/plain 且附带 nosniff）或输入恒为常量。",
        "traps": "仅设置 X-XSS-Protection 头不能视为有效防护；仅做 URL 编码或 Base64 编解码还原不构成 HTML 转义。",
    },
    "CWE-78": {
        "name": "OS Command Injection",
        "true_positive": "外部不可信输入经可达路径拼入 shell 命令字符串（Runtime.exec(String)、sh -c / cmd /c 参数、os.system、subprocess(..., shell=True)），或作为可执行程序名本身。",
        "exclude_when": "使用参数数组（ProcessBuilder/exec(String[]) 且不经过 sh -c/cmd /c）且命令名固定、外部值仅作安全数据参数不改变命令语义，或经严格字母数字白名单/常量分支替代。",
        "traps": "传入 ProcessBuilder(\"sh\", \"-c\", \"echo \" + bar) 虽是数组形式，但 `-c` 后仍是 shell 解析，属于真漏洞。",
    },
    "CWE-22": {
        "name": "Path Traversal",
        "true_positive": "外部不可信输入经可达路径参与构造文件路径并用于读写/删除/下载（File、FileInputStream/OutputStream、Paths.get、open、send_file），允许 `../` 或绝对路径逃逸出基目录。",
        "exclude_when": "经 canonicalize/getCanonicalPath/Path.normalize+toAbsolutePath 后明确校验 `startsWith(baseDirCanonical + separator)`，或仅取 FilenameUtils.getName/os.path.basename/secure_filename 且禁止路径分隔符，或分支恒为常量路径。",
        "traps": "仅把 `../` 替换一次（非递归）可被 `....//` 绕过；仅 `startsWith(\"/base\")` 未带目录分隔符可被 `/base-secret` 绕过。",
    },
    "CWE-90": {
        "name": "LDAP Injection",
        "true_positive": "外部不可信输入经可达路径直接拼入 LDAP 搜索过滤器（DirContext.search filter）或 DN 字符串。",
        "exclude_when": "使用 SearchControls 配合 filterArgs 参数化数组（`{0}` 占位符）传值，或经 ESAPI.encodeForLDAP / encodeForDN 严格转义，或输入恒为常量。",
        "traps": "HTML 转义或 URL 编码不防 LDAP 过滤器注入（需转义 `* ( ) \\ NUL`）。",
    },
    "CWE-643": {
        "name": "XPath Injection",
        "true_positive": "外部不可信输入经可达路径直接拼接进 XPath.compile / XPath.evaluate 表达式。",
        "exclude_when": "使用预编译参数/XPathVariableResolver 绑定外部值，或经 ESAPI.encodeForXPath / 严格白名单校验，或输入恒为常量。",
        "traps": "常规 HTML/SQL 转义不防 XPath 注入。",
    },
    "CWE-501": {
        "name": "Trust Boundary Violation",
        "true_positive": "未经校验或未鉴权的外部不可信输入直接写入服务端信任存储（HttpSession.setAttribute/putValue、服务端安全上下文），使后续受信任代码误信该属性。",
        "exclude_when": "写入的值经可达分支计算后恒为受信任常量，或在写入前完成严格白名单/认证校验。",
        "traps": "把参数经过 HashMap/List/字符串反转/Base64 往返后再放入 session 依然是不可信输入。",
    },
    "CWE-327": {
        "name": "Weak Cryptography",
        "true_positive": "使用已被攻破的对称加密算法或弱工作模式：DES、3DES/DESede、RC2、RC4、Blowfish、任何算法的 ECB 模式（如 AES/ECB/*）、或使用固定弱密钥/无认证的弱配置。",
        "exclude_when": "使用强现代算法与安全模式（如 AES/GCM/NoPadding、AES/CCM、AES/CBC/PKCS5Padding 配合随机 IV、ChaCha20-Poly1305）或该分支不可达。",
        "traps": "Cipher.getInstance(\"AES\") 在 Java 中默认等价于 AES/ECB/PKCS5Padding，属于弱模式（真漏洞）。",
    },
    "CWE-328": {
        "name": "Weak Hash",
        "true_positive": "使用已存在实用碰撞攻击的弱哈希算法：MD2、MD4、MD5、SHA-1/SHA1（MessageDigest.getInstance、DigestUtils.md5*/sha1*、hashlib.md5/sha1）。",
        "exclude_when": "使用 SHA-256、SHA-384、SHA-512、SHA3-*、PBKDF2/bcrypt/scrypt/Argon2 等强哈希算法，或弱算法调用分支经 eval_expr 验证不可达。",
        "traps": "仅对输入加盐或多次迭代 MD5/SHA-1 在标准密码学与 OWASP 口径下仍属 CWE-328。",
    },
    "CWE-330": {
        "name": "Weak Randomness",
        "true_positive": "使用非密码学安全伪随机数生成器（java.util.Random、Math.random()、Python random.*、JS Math.random()）生成令牌、会话 ID、Cookie 值、密码重置码、验证码、盐或密钥。",
        "exclude_when": "使用 java.security.SecureRandom、Python secrets/os.urandom、Go crypto/rand、Node crypto.randomBytes，或明确仅用于非安全用途（如采样/UI 抖动）。",
        "traps": "给 java.util.Random 传入时间戳或简单种子依然可预测，属于真漏洞。",
    },
    "CWE-614": {
        "name": "Insecure Cookie (Missing Secure Flag)",
        "true_positive": "创建 Cookie 并通过 response.addCookie / set_cookie 下发时，显式设置 setSecure(false)/secure=False 或全程未调用 setSecure(true)（尤其含会话/敏感标识）。",
        "exclude_when": "在响应下发该 Cookie 前明确调用了 cookie.setSecure(true) / secure=True（且不会被后续代码覆盖为 false），或该分支不可达。",
        "traps": "仅设置 HttpOnly(true) 不能替代 Secure(true)；必须核查同一 Cookie 对象是否真正设置了 setSecure(true)。",
    },
    "CWE-918": {
        "name": "Server-Side Request Forgery (SSRF)",
        "true_positive": "外部不可信输入控制服务端出站请求的目标主机、协议或完整 URL（URL.openConnection、HttpClient、requests.get、http.Get、fetch），且未校验协议与解析后 IP。",
        "exclude_when": "目标主机严格限制在固定白名单域名/枚举，且禁止重定向或对每次解析 IP 拦截回环/私网/链路本地（127.0.0.0/8, 10/8, 169.254/16 等）与非 http/https 协议。",
        "traps": "仅检查 URL 字符串前缀（如 startsWith(\"https://good.com\")）可被 `https://good.com.evil.com` 或 `@` userinfo 绕过。",
    },
    "CWE-611": {
        "name": "XML External Entity (XXE)",
        "true_positive": "解析外部不可信 XML（DocumentBuilderFactory、SAXParserFactory、XMLInputFactory、TransformerFactory、lxml）未禁用 DOCTYPE 与外部实体加载。",
        "exclude_when": "明确设置 disallow-doctype-decl=true 或同时关闭 external-general-entities、external-parameter-entities 与 load-external-dtd（StAX 关闭 SUPPORT_DTD 与 IS_SUPPORTING_EXTERNAL_ENTITIES）。",
        "traps": "仅设置 XIncludeAware(false) 不足以防御 XXE。",
    },
    "CWE-502": {
        "name": "Deserialization of Untrusted Data",
        "true_positive": "对外部不可信字节流调用危险反序列化（Java ObjectInputStream.readObject、Python pickle/yaml.load 无 SafeLoader、Node serialize）。",
        "exclude_when": "使用纯数据格式（JSON）或严格白名单类过滤器（ObjectInputFilter / resolveClass 白名单）/ yaml.safe_load。",
        "traps": "在反序列化之后再做类型转换（cast）无法阻止 gadget 在 readObject 期间触发 RCE。",
    },
    "CWE-862": {
        "name": "Missing Authorization / IDOR (CWE-862/863/639)",
        "true_positive": "敏感读/写/管理接口缺失鉴权中间件或未核对资源归属（tenant_id / owner_id / user_id 与当前认证主体一致），允许未登录访问或跨用户/跨租户越权。",
        "exclude_when": "路由注册、全局中间件或 handler 入口已验证有效认证主体并强制按当前主体过滤/比对资源所有权。",
        "traps": "仅在前端隐藏入口或仅校验客户端传入的 user_id 字段（未绑定服务端 session/JWT 主体）不构成授权保护。",
    },
}

ALIASES: dict[str, str] = {
    "sqli": "CWE-89",
    "sql": "CWE-89",
    "89": "CWE-89",
    "xss": "CWE-79",
    "79": "CWE-79",
    "cmdi": "CWE-78",
    "cmd": "CWE-78",
    "78": "CWE-78",
    "pathtraver": "CWE-22",
    "path": "CWE-22",
    "22": "CWE-22",
    "ldapi": "CWE-90",
    "ldap": "CWE-90",
    "90": "CWE-90",
    "xpathi": "CWE-643",
    "xpath": "CWE-643",
    "643": "CWE-643",
    "trustbound": "CWE-501",
    "501": "CWE-501",
    "crypto": "CWE-327",
    "327": "CWE-327",
    "hash": "CWE-328",
    "328": "CWE-328",
    "weakrand": "CWE-330",
    "random": "CWE-330",
    "330": "CWE-330",
    "securecookie": "CWE-614",
    "cookie": "CWE-614",
    "614": "CWE-614",
    "ssrf": "CWE-918",
    "918": "CWE-918",
    "xxe": "CWE-611",
    "611": "CWE-611",
    "deser": "CWE-502",
    "502": "CWE-502",
    "idor": "CWE-862",
    "auth": "CWE-862",
    "862": "CWE-862",
    "863": "CWE-862",
    "639": "CWE-862",
}


def normalize_cwe(query: str) -> str:
    raw = str(query or "").strip()
    if not raw:
        return ""
    m = CWE_NUM_RE.search(raw)
    if m:
        key = f"CWE-{m.group(1)}"
        if key in PLAYBOOKS:
            return key
        return ALIASES.get(m.group(1), "")
    return ALIASES.get(raw.lower(), "")


def lookup(query: str) -> str:
    """按 CWE 编号或类别别名返回精炼判别指南；未命中时列出可用 CWE。"""
    key = normalize_cwe(query)
    if not key or key not in PLAYBOOKS:
        avail = ", ".join(sorted(PLAYBOOKS))
        return f"[cwe_guide] 未收录 {query!r}；可用编号：{avail}"
    pb = PLAYBOOKS[key]
    return (
        f"[{key} · {pb['name']} 判别准则]\n"
        f"- 成立条件：{pb['true_positive']}\n"
        f"- 有效防护（应排除）：{pb['exclude_when']}\n"
        f"- 常见陷阱：{pb['traps']}"
    )


def infer_playbook_for_candidate(cand: dict) -> str:
    """从候选的 cwe/title/description 推断对应 CWE 判别准则，未命中返回空串。"""
    for field in ("cwe", "title", "description"):
        val = str(cand.get(field) or "")
        key = normalize_cwe(val)
        if key:
            return lookup(key)
    haystack = " ".join(str(cand.get(k) or "") for k in ("title", "description")).lower()
    for alias, key in ALIASES.items():
        if len(alias) >= 3 and alias in haystack:
            return lookup(key)
    return ""
