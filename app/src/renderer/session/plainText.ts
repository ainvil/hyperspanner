import type { ClientState } from "../../shared/api.ts";

export const plainText = (spans: ClientState["statuses"][number]["spans"]) => spans.map((s) => s.text).join("");
