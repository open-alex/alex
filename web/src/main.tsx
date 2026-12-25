// 先于页面代码：页面里写在组件外面的文字，载入时就要知道用哪种语言。
import { i18n } from "./i18n";
import "./lib/appearance";
import { I18nProvider } from "@lingui/react";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { Router } from "wouter";
import { App } from "./App";
import "./index.css";
import { aroundNav } from "./lib/leaving";

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <I18nProvider i18n={i18n}>
      <Router aroundNav={aroundNav}>
        <App />
      </Router>
    </I18nProvider>
  </StrictMode>,
);
