import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App.tsx";
import cards from "./cards/index.ts";
import commands from "./commands/index.ts";
import machines from "./machines/index.tsx";
import { API_VERSION } from "./mods/api.ts";
import { loadMod } from "./mods/registry.ts";
import { onCommandKey } from "./mods/run.ts";
import { listen } from "./store.ts";
import "./styles/index.css";

loadMod({ name: "hyperspanner", api: API_VERSION }, cards);
loadMod({ name: "hyperspanner", api: API_VERSION }, commands);
loadMod({ name: "hyperspanner", api: API_VERSION }, machines);
window.addEventListener("keydown", onCommandKey);

const root = document.getElementById("root");
if (root)
  createRoot(root).render(
    <StrictMode>
      <App />
    </StrictMode>,
  );
listen();
