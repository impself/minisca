import react from '@vitejs/plugin-react';
import { defineConfig, loadEnv } from 'vite';

// 开发时 API 请求经同源代理转发到本地 Go 服务，浏览器始终同源访问。
export default defineConfig(({ mode }) => ({
  plugins: [react()],
  server: {
    port: 5173,
    proxy: {
      '/api': loadEnv(mode, '.', 'MINISCA_').MINISCA_DEV_API || 'http://127.0.0.1:8080',
    },
  },
}));
