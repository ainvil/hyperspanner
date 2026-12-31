import { defineConfig } from "vitest/config";
import { alias } from "./electron.vite.config.ts";

export default defineConfig({ resolve: { alias }, test: { include: ["tests/unit/**/*.test.{ts,tsx}"] } });
