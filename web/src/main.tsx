import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "./index.css";
import "./styles/workspace.css";
import "./styles/decisions.css";
import "./components/workspace/livework.css";
import { App } from "./App";
import { ErrorBoundary } from "./components/ade/ErrorBoundary";

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <ErrorBoundary>
      <App />
    </ErrorBoundary>
  </StrictMode>,
);
