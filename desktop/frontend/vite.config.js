import { defineConfig } from 'vite';

export default defineConfig({
  // WebView2 (Windows) and WebKitGTK (Linux) both support modern JS.
  build: { target: 'es2022' },
});
