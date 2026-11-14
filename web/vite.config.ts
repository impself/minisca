import react from '@vitejs/plugin-react';
import { defineConfig } from 'vite';

// 开发时 API 请求经同源代理转发到本地 Go 服务，浏览器始终同源访问。
export default defineConfig({
  plugins: [react()],
  server: {
    port: 5173,
    proxy: {
      '/api': 'http://127.0.0.1:8018',
    },
  },
});
