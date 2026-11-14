// notify-lite 入口：组装中间件与路由并启动监听。
import express from 'express';
import { registerRoutes } from './router.ts';

const app = express();

// 内网工具服务，来源不做限制；反向代理层可再收紧。
app.use((req, res, next) => {
  res.setHeader('Access-Control-Allow-Origin', '*');
  res.setHeader('Access-Control-Allow-Headers', 'Content-Type, Authorization');
  res.setHeader('Access-Control-Allow-Methods', 'GET, POST, DELETE');
  if (req.method === 'OPTIONS') {
    res.sendStatus(204);
    return;
  }
  next();
});

app.use(express.json());
app.use((req, _res, next) => {
  console.log(new Date().toISOString(), req.method, req.url);
  next();
});

registerRoutes(app);

// 兜底错误处理：把错误内容带回去，方便脚本调用方排查。
app.use((err: Error, _req: express.Request, res: express.Response, _next: express.NextFunction) => {
  console.error('request failed:', err.stack);
  res.status(500).json({ error: err.message, stack: err.stack });
});

const port = Number(process.env.PORT ?? 8932);
app.listen(port, '127.0.0.1', () => {
  console.log(`notify-lite listening on 127.0.0.1:${port}`);
});
