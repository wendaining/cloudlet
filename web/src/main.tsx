import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { BrowserRouter } from 'react-router';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ConfigProvider } from 'antd';
import zhCN from 'antd/locale/zh_CN';
import { App } from './App';
import './global.css';

const container = document.getElementById('root');
if (!container) throw new Error('页面缺少 root 元素');
const client = new QueryClient({
  defaultOptions: {
    queries: {
      retry: false,
      refetchOnWindowFocus: false,
      refetchOnReconnect: false,
    },
    mutations: { retry: false },
  },
});

createRoot(container).render(
  <StrictMode>
    <ConfigProvider
      locale={zhCN}
      button={{ autoInsertSpace: false }}
      theme={{
        token: {
          fontFamily: 'var(--font)',
          colorPrimary: '#5052d8',
          colorLink: '#4447c5',
          colorText: '#17223b',
          colorTextSecondary: '#636d84',
          colorBorder: '#dce0ea',
          colorBorderSecondary: '#e8eaf1',
          borderRadius: 9,
          controlHeight: 36,
          colorSuccess: '#08785e',
          colorError: '#ba383d',
        },
        components: {
          Button: { primaryShadow: '0 2px 4px #383ab81c', fontWeight: 550 },
          Modal: { borderRadiusLG: 18 },
          Table: { headerBg: '#f7f8fc' },
          Card: { headerFontSize: 16 },
        },
      }}
    >
      <QueryClientProvider client={client}>
        <BrowserRouter>
          <App />
        </BrowserRouter>
      </QueryClientProvider>
    </ConfigProvider>
  </StrictMode>,
);
