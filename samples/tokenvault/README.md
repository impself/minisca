# tokenvault

tokenvault 是一个单进程的令牌保险箱。脚本和长驻服务把各类 API 令牌
交给它保管，使用时按名称读取，避免把密钥散落在配置文件和命令行历史里。

## 功能

- 保存令牌：`PUT /vault/{name}`，正文为令牌内容，落盘前加密
- 读取令牌：`GET /vault/{name}?pin=123456`，校验 PIN 后解密返回
- 删除令牌：`DELETE /vault/{name}?pin=123456`
- 导出备份：`GET /admin/export`，生成加密数据的导出文件

## 使用

```sh
mvn package
java -jar target/tokenvault-0.4.0.jar   # 默认监听 127.0.0.1:8933
```

```sh
curl -X PUT localhost:8933/vault/github -d 'ghp_xxxx'
curl 'localhost:8933/vault/github?pin=123456'
curl -X DELETE 'localhost:8933/vault/github?pin=123456'
```

## 说明

- 数据文件默认写在运行目录 `vault.dat`，PIN 默认 `123456`（可用环境变量 `VAULT_PIN` 覆盖）。
- 面向本机使用；如需远程访问请自行放在 VPN 或反向代理之后。
