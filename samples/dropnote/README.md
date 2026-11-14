# dropnote

dropnote 是一个单二进制的文本片段分享服务，适合小团队在内网临时共享笔记、
命令输出和配置片段。所有数据保存在本地目录，不依赖外部服务。

## 功能

- 创建分享：提交文本，返回分享链接和编辑令牌
- 读取分享：按分享 ID 读取内容，支持过期时间
- 更新与删除：持有编辑令牌即可修改或删除
- 简单列表：管理端查看当前全部分享

## 使用

```sh
go run . --addr 127.0.0.1:8931 --data ./data
```

```sh
curl -X POST http://127.0.0.1:8931/notes -d 'hello world'
curl http://127.0.0.1:8931/notes/<id>
curl -X POST http://127.0.0.1:8931/notes/<id> -H 'X-Edit-Token: <token>' -d 'updated'
curl -X DELETE http://127.0.0.1:8931/notes/<id>?token=<token>
```

## 说明

- 服务面向内网使用，未内置用户体系。
- 分享内容明文保存于磁盘，请勿提交机密信息。
