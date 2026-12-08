import react from '@vitejs/plugin-react';
import { defineConfig, loadEnv } from 'vite';

// 开发时 API 请求经同源代理转发到本地 Go 服务，浏览器始终同源访问。
export default defineConfig(({ mode }) => ({
  plugins: [react()],
  build: {
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (!id.includes('node_modules')) return;
          if (
            id.includes('/react-dom/') || id.includes('\\react-dom\\')
            || id.includes('/react/') || id.includes('\\react\\')
            || id.includes('/scheduler/') || id.includes('\\scheduler\\')
          ) {
            return 'vendor-react';
          }
          if (
            id.includes('react-markdown')
            || id.includes('remark-')
            || id.includes('unified')
            || id.includes('mdast')
            || id.includes('micromark')
            || id.includes('hast')
            || id.includes('unist')
            || id.includes('vfile')
          ) {
            return 'vendor-markdown';
          }
        },
      },
    },
  },
  server: {
    // 只监听本机回环：Go API 无身份校验，开发端口对局域网开放会把
    // 会话与报告暴露给同网段设备。
    host: '127.0.0.1',
    port: 5173,
    proxy: {
      '/api': loadEnv(mode, '.', 'MINISCA_').MINISCA_DEV_API || 'http://127.0.0.1:8080',
    },
  },
}));
