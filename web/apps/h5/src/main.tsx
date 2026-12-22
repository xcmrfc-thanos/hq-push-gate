import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "@hq/web-core/src/i18n";
import { App } from "@/app/app";
import "@/app/styles/index.css";
import { initRum } from "./rum";

initRum();

const root = document.getElementById("root");
if (!root) throw new Error("#root not found");

createRoot(root).render(
  <StrictMode>
    <App />
  </StrictMode>,
);
