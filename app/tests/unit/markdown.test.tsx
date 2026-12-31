import { Markdown } from "hyperspanner";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vitest";

const html = (text: string) =>
  renderToStaticMarkup(<Markdown text={text} />).replace(/^<div class="markdown">|<\/div>$/g, "");

test("HTML in an answer shows as text, and runs nothing", () => {
  expect(html('<img src=x onerror="alert(1)">')).toBe("&lt;img src=x onerror=&quot;alert(1)&quot;&gt;");
  expect(html("a <b>b</b><br>c")).toBe("<p>a &lt;b&gt;b&lt;/b&gt;<br/>c</p>");
});

test("only web and mail addresses are links", () => {
  expect(html("[a](javascript:alert(1)) [b](src/b.ts)")).toBe(
    '<p><span title="javascript:alert(1)">a</span> <span title="src/b.ts">b</span></p>',
  );
  expect(html("https://x.y/?a=1&b=2")).toContain('href="https://x.y/?a=1&amp;b=2"');
  expect(html("![A chart](https://x.y/c.png)")).toContain(">A chart</a>");
  expect(html("[![build](https://i.x/p.png)](https://ci.x)").match(/<a [^>]*href="[^"]*"/g)).toHaveLength(1);
});

test("text that nests too deep stays text", () => {
  for (const depth of [100, 1000, 5000]) {
    const drawn = html(`${">".repeat(depth)} deep`);
    expect(drawn).toContain("deep");
    expect(drawn.match(/<blockquote>/g)?.length ?? 0).toBeLessThan(50);
  }
});

test("an answer that has only begun is drawn as far as it goes", () => {
  expect(html("```ts\nconst a")).toContain("const a");
  expect(html("1. one\n2. ")).toMatch(/^<ol start="1"><li>one<\/li><li>/);
  expect(html("| a |\n| - |\n| b")).toContain("<td>b</td>");
});
