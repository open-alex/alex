import { i18n } from "./i18n";
import "./lib/appearance";
import { I18nProvider } from "@lingui/react";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { Router } from "wouter";
import { App } from "./App";
import { Safe } from "./components/Safe";
import "./index.css";
import { aroundNav } from "./lib/leaving";

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <I18nProvider i18n={i18n}>
      <Safe>
        <Router aroundNav={aroundNav}>
          <App />
        </Router>
      </Safe>
    </I18nProvider>
  </StrictMode>,
);
