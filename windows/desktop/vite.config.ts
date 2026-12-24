import react from '@vitejs/plugin-react';
import tailwindcss from '@tailwindcss/vite';
import { defineConfig } from 'vite';

// 界面来自共用包 @lunaris/ui（仓库根目录的 npm workspace），依赖从仓库根目录的 node_modules 解析。
export default defineConfig({
  plugins: [react(), tailwindcss()],
  base: './',
  build: { outDir: 'dist', emptyOutDir: true, chunkSizeWarningLimit: 2500 },
  server: { port: 5199, strictPort: true },
  resolve: { dedupe: ['react', 'react-dom'] },
});
