// A long run, during which a test can cut the connection.

const words = (name: string, n: number) => Array.from({ length: n }, (_, i) => `${name}${i}`).join(" ");
const FIRST = words("first", 40);
const SECOND = words("second", 60);

/** A run with two texts and a tool call between them. `every`: the ms before each of about 200 pieces. */
export const run = (every: number) => ({
  default: [
    { assistant: { text: FIRST, chunk: 4, every, tools: [{ name: "bash", args: { command: "make" } }] } },
    { tool: { name: "bash", output: "built" } },
    { assistant: { text: SECOND, chunk: 4, every } },
  ],
});
/** The timeline after the message "Build it" and the whole run. */
export const DONE = ["user: Build it", `assistant: ${FIRST}`, "tool: $ makebuilt", `assistant: ${SECOND}`];
