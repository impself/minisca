import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { XProvider } from '@ant-design/x';
import zhCN from 'antd/locale/zh_CN';
import App from './App';

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <XProvider locale={zhCN}>
      <App />
    </XProvider>
  </StrictMode>,
);
