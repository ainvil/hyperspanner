import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App.tsx";
import cards from "./cards/index.ts";
import commands from "./commands/index.ts";
import machines from "./machines/index.tsx";
import { API_VERSION } from "./plugins/api.ts";
import { loadPlugin } from "./plugins/registry.ts";
import { onCommandKey } from "./plugins/run.ts";
import { listen } from "./store.ts";
import "./styles/index.css";
import terminals from "./terminals/index.tsx";

loadPlugin({ name: "hyperspanner", api: API_VERSION }, cards);
loadPlugin({ name: "hyperspanner", api: API_VERSION }, commands);
loadPlugin({ name: "hyperspanner", api: API_VERSION }, machines);
loadPlugin({ name: "hyperspanner", api: API_VERSION }, terminals);
window.addEventListener("keydown", onCommandKey);

const root = document.getElementById("root");
if (root)
  createRoot(root).render(
    <StrictMode>
      <App />
    </StrictMode>,
  );
listen();
