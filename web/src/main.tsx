import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "@/App";
import { Toaster } from "@/components/ui/sonner";
import { TooltipProvider } from "@/components/ui/tooltip";
import { initializeAppearance } from "@/lib/host-appearance";
import "./index.css";

// 作者：long。在首次渲染前应用宿主主题，避免 iframe 初始白屏与宿主深色闪烁。
const disposeAppearance = initializeAppearance();
if (import.meta.hot) import.meta.hot.dispose(disposeAppearance);

const root = document.getElementById("root");
if (!root) throw new Error("missing #root element");

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      // 用量数据变化快，但窗口聚焦重拉在管理中心 iframe 里太频繁
      staleTime: 15_000,
      refetchOnWindowFocus: false,
      retry: 1,
    },
  },
});

createRoot(root).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <TooltipProvider>
        <App />
        <Toaster position="top-center" />
      </TooltipProvider>
    </QueryClientProvider>
  </StrictMode>,
);
