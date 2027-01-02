// A web server on a machine, in a browser at its address on the server.

import { writeFileSync } from "node:fs";
import { createServer, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { join } from "node:path";
import { expect } from "@playwright/test";
import { createServer as createVite } from "vite";
import { test } from "./machine.ts";
import { send, startSession } from "./window.ts";

test("a page updates itself while its code changes", async ({ page, machine, server }) => {
  const m = machine({});
  const s = await server(m);
  const token = await s.signInApp();
  const added = (await s.ask(token, "POST", "/api/machines", { name: "Dev box" })) as { token: string };
  await m.joinWith(added.token);

  const root = join(m.home, "project");
  writeFileSync(
    join(root, "index.html"),
    '<h1></h1><input aria-label="Name"><script type="module" src="/main.js"></script>',
  );
  writeFileSync(join(root, "title.js"), 'export const title = "The first title";');
  writeFileSync(
    join(root, "main.js"),
    `import { title } from "./title.js";
const show = (text) => { document.querySelector("h1").textContent = text; };
show(title);
import.meta.hot.accept("./title.js", (changed) => show(changed.title));`,
  );
  const vite = await createVite({
    root,
    configFile: false,
    logLevel: "silent",
    server: { host: "127.0.0.1", port: 0, allowedHosts: [".apps.localhost"] },
  });
  try {
    await vite.listen();
    const { port } = (vite.httpServer as Server).address() as AddressInfo;
    const address = s.webAddress("dev-box", port);
    await page.goto(`${address}/?from=a-link`);
    await page.getByLabel("sub").fill("ada");
    const connected = page.waitForEvent("websocket");
    await page.getByRole("button", { name: "Sign in" }).click();
    await expect(page.getByRole("heading")).toHaveText("The first title");
    expect(page.url()).toBe(`${address}/?from=a-link`);
    expect(new URL((await connected).url()).host).toBe(new URL(address).host);

    // The page takes the change without loading again, which would empty the field.
    await page.getByLabel("Name").fill("Ada");
    writeFileSync(join(root, "title.js"), 'export const title = "The second title";');
    await expect(page.getByRole("heading")).toHaveText("The second title");
    await expect(page.getByLabel("Name")).toHaveValue("Ada");
  } finally {
    await vite.close();
  }
});

test("a page looks again until its web server listens, and a page at another address cannot use it", async ({
  page,
  machine,
  server,
}) => {
  const m = machine({});
  const s = await server(m);
  const added = (await s.ask(await s.signInApp(), "POST", "/api/machines", { name: "box" })) as { token: string };
  await m.joinWith(added.token);

  const asked: string[] = [];
  const web = createServer((req, res) => {
    asked.push(req.url ?? "");
    res.setHeader("Content-Type", "text/html").end("<h1>It runs</h1>");
  }).listen(0, "127.0.0.1");
  await new Promise((r) => web.once("listening", r));
  const { port } = web.address() as AddressInfo;
  await new Promise((r) => web.close(r));

  await page.goto(s.webAddress("box", port));
  await page.getByLabel("sub").fill("ada");
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("heading")).toHaveText(`Nothing listens on port ${port}`);
  web.listen(port, "127.0.0.1");
  await expect(page.getByRole("heading")).toHaveText("It runs");

  const other = createServer((_, res) => res.setHeader("Content-Type", "text/html").end("<h1>Another page</h1>"));
  await new Promise<void>((r) => other.listen(0, "127.0.0.1", r));
  try {
    await page.goto(s.webAddress("box", (other.address() as AddressInfo).port));
    await expect(page.getByRole("heading")).toHaveText("Another page");
    asked.length = 0;
    const socket = await page.evaluate(
      async (address) => {
        const options: RequestInit = { mode: "no-cors", credentials: "include" };
        await fetch(`${address}/get`, options);
        await fetch(`${address}/post`, { ...options, method: "POST" });
        for (const kind of ["img", "iframe", "script"] as const) {
          const element = document.createElement(kind);
          element.src = `${address}/${kind}`;
          document.body.append(element);
          await new Promise((r) => {
            element.onload = element.onerror = r;
          });
        }
        const socket = new WebSocket(`${address.replace("http", "ws")}/socket`);
        return new Promise((r) => {
          socket.onopen = () => r("open");
          socket.onerror = () => r("refused");
        });
      },
      s.webAddress("box", port),
    );
    expect(socket).toBe("refused");
    expect(asked).toEqual([]);
    // A link there works.
    await page.evaluate(
      (address) => {
        location.href = `${address}/link`;
      },
      s.webAddress("box", port),
    );
    await expect(page.getByRole("heading")).toHaveText("It runs");
    expect(asked).toContain("/link");
  } finally {
    other.close();
    web.close();
  }
});

test("a link to localhost in a chat opens the web address of the session's machine", async ({ machine }) => {
  const links = [
    "http://localhost:5173",
    "http://127.0.0.1:8080/a%20b/?x=1&y=2#part",
    "http://[::1]:3000/one/two",
    "http://localhost/",
    "http://example.com:5173/localhost",
    "mailto:ada@example.com",
  ];
  const m = machine({
    default: [{ assistant: { text: `Look at ${links[0]}\n\n${links.map((l, i) => `[link ${i}](${l})`).join("\n")}` } }],
  });
  const page = await m.open();
  await startSession(page);
  await send(page, "Go");
  const server = m.server;
  if (!server) throw new Error("The machine has no server");
  const at = (port: number) => server.webAddress("devbox", port);

  const opened = [`${at(5173)}/`];
  await page.getByRole("link", { name: links[0], exact: true }).click();
  await expect.poll(() => m.links()).toEqual(opened);
  const leadsTo = [`${at(5173)}/`, `${at(8080)}/a%20b/?x=1&y=2#part`, `${at(3000)}/one/two`, ...links.slice(3)];
  for (const [i, address] of leadsTo.entries()) {
    await page.getByRole("link", { name: `link ${i}`, exact: true }).click();
    opened.push(address);
    await expect.poll(() => m.links()).toEqual(opened);
  }
  expect(m.dialogs()).toEqual([]);

  await server.dropWebAddresses();
  // The app first has to connect again, and until then it knows the address from before.
  await expect(async () => {
    await page.getByRole("link", { name: "link 0", exact: true }).click();
    await expect.poll(() => m.dialogs().length, { timeout: 1000 }).toBeGreaterThan(0);
  }).toPass();
  expect(m.dialogs()[0]).toEqual({
    title: "The link did not open",
    text: "It leads to port 5173 of the machine “devbox”. Your server has no web addresses, with which your browser could reach it.",
  });
  const before = m.links();
  await page.getByRole("link", { name: "link 4", exact: true }).click();
  await expect.poll(() => m.links()).toEqual([...before, links[4]]);
});
