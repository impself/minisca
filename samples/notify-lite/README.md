# notify-lite

notify-lite 是一个轻量的 webhook 通知服务，适合个人与小团队把脚本、定时任务
的执行结果推送到自己的聊天群或自定义接入点。

## 功能

- 渠道管理：注册多个通知渠道（名称 + 回调 URL + 可选模板变量）
- 模板渲染：消息标题与正文支持 `{{变量}}` 替换
- 消息转发：渲染完成后按渠道配置转发到回调地址
- API Token：签发与校验调用凭据，管理接口需要管理员 Token

## 使用

```sh
npm install
npm start   # 默认监听 127.0.0.1:8932
```

```sh
curl -X POST localhost:8932/channels -H 'Content-Type: application/json' \
  -d '{"name":"ops","url":"https://example.com/hook","vars":{"room":"ops-room"}}'
curl -X POST localhost:8932/notify/ops -H 'Content-Type: application/json' \
  -d '{"title":"部署完成","body":"版本 {{version}} 已上线","vars":{"version":"1.2.0"}}'
```

## 说明

- 渠道数据保存在内存中，重启后需要重新注册。
- 回调地址由渠道创建者自行负责，服务本身不做地址白名单。
