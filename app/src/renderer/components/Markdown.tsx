import { Lexer, type Token, type Tokens, type TokensList } from "marked";
import { Fragment, memo, type ReactNode, useDeferredValue, useMemo } from "react";
import { Code } from "./Code.tsx";

/** Markdown, as pi writes it. It may still grow. HTML in it shows as text. */
export function Markdown({ text }: { text: string }) {
  // If the window cannot keep up with a long answer, it skips some of the steps between.
  const now = useDeferredValue(text);
  const { blocks, links } = useMemo(() => {
    const tokens = lex(now);
    return { blocks: tokens as Token[], links: JSON.stringify(tokens.links) };
  }, [now]);
  return (
    <div className="markdown">
      {blocks.map((token, i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: the text grows at its end, so a block keeps its place
        <Block key={i} token={token} links={links} />
      ))}
    </div>
  );
}

function lex(text: string): TokensList {
  try {
    return Lexer.lex(text);
  } catch {
    // The lexer calls itself for each level, and thousands of levels are too many for it.
    return Object.assign([{ type: "text", raw: text, text }], { links: {} });
  }
}

/** Deeper parts show as text: a line of a thousand `>` would otherwise end the window's process. */
const DEEPEST = 40;

/** Draws a block again only if its text has changed, or if an address that a link can name has. */
const Block = memo(
  ({ token }: { token: Token; links: string }) => <>{draw(token, 0)}</>,
  (a, b) => a.token.type === b.token.type && a.token.raw === b.token.raw && a.links === b.links,
);

const drawAll = (tokens: Token[] | undefined, depth: number): ReactNode =>
  // biome-ignore lint/suspicious/noArrayIndexKey: a token has no identity but its place
  tokens?.map((token, i) => <Fragment key={i}>{draw(token, depth + 1)}</Fragment>);

/** Marked's lexer leaves references such as `&amp;` in the text. */
function decode(text: string): string {
  if (!/&[#\w]+;/.test(text)) return text;
  const area = document.createElement("textarea");
  area.innerHTML = text;
  return area.value;
}

/** The window's main process opens these in the browser (`openWindow` in src/main/index.ts). */
const OUTSIDE = /^(https?|mailto):/i;

function draw(token: Token, depth: number): ReactNode {
  if (depth > DEEPEST) return token.raw;
  // Marked's `Token` also allows types of extensions, so TypeScript cannot narrow it by its type.
  switch (token.type) {
    case "space":
    case "def":
      return null;
    case "heading": {
      const { depth, tokens } = token as Tokens.Heading;
      const Heading = `h${depth}` as "h1";
      return <Heading>{drawAll(tokens, depth)}</Heading>;
    }
    case "paragraph":
      return <p>{drawAll(token.tokens, depth)}</p>;
    case "blockquote":
      return <blockquote>{drawAll(token.tokens, depth)}</blockquote>;
    case "hr":
      return <hr />;
    case "code": {
      const { text, lang } = token as Tokens.Code;
      return <Code code={text} language={/^[^\s{,:]+/.exec(lang ?? "")?.[0].toLowerCase() ?? "text"} />;
    }
    case "list": {
      const { ordered, start, items } = token as Tokens.List;
      const entries = items.map((item, i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: an entry has no identity but its place
        <li key={i} data-task={item.task || undefined}>
          {drawAll(item.tokens, depth)}
        </li>
      ));
      return ordered ? <ol start={Number(start)}>{entries}</ol> : <ul>{entries}</ul>;
    }
    case "checkbox":
      return <input type="checkbox" checked={(token as Tokens.Checkbox).checked} readOnly tabIndex={-1} />;
    case "table":
      return <Table table={token as Tokens.Table} depth={depth} />;
    case "strong":
      return <strong>{drawAll(token.tokens, depth)}</strong>;
    case "em":
      return <em>{drawAll(token.tokens, depth)}</em>;
    case "del":
      return <del>{drawAll(token.tokens, depth)}</del>;
    case "codespan":
      return <code>{(token as Tokens.Codespan).text}</code>;
    case "br":
      return <br />;
    case "link": {
      const { href, autolink, tokens, text } = token as Tokens.Link;
      return (
        <Link href={autolink ? href : decode(href)}>
          {autolink ? text : drawAll(tokens.map(withoutPicture), depth)}
        </Link>
      );
    }
    case "image": {
      // The page's policy lets it load no picture from elsewhere, so it links to one.
      const { href, text } = token as Tokens.Image;
      return <Link href={decode(href)}>{decode(text) || href}</Link>;
    }
    case "escape":
      return (token as Tokens.Escape).text;
    case "html":
      return /^<br\s*\/?>$/i.test(token.raw) ? <br /> : token.raw;
    case "text":
      return token.tokens ? drawAll(token.tokens, depth) : decode((token as Tokens.Text).text);
    default:
      return token.raw;
  }
}

/** A picture is a link itself, and a link cannot hold another one. */
const withoutPicture = (token: Token): Token =>
  token.type === "image" ? { type: "text", raw: token.raw, text: token.text } : token;

function Link({ href, children }: { href: string; children: ReactNode }) {
  // Any other address, such as a file's path, leads nowhere from here.
  if (!OUTSIDE.test(href)) return <span title={href}>{children}</span>;
  return (
    <a href={href} title={href} target="_blank" rel="noreferrer">
      {children}
    </a>
  );
}

function Table({ table, depth }: { table: Tokens.Table; depth: number }) {
  const row = (cells: Tokens.TableCell[], Cell: "th" | "td") => (
    <tr>
      {cells.map((cell, i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: a cell has no identity but its column
        <Cell key={i} style={{ textAlign: cell.align ?? undefined }}>
          {drawAll(cell.tokens, depth)}
        </Cell>
      ))}
    </tr>
  );
  return (
    <div className="table">
      <table>
        <thead>{row(table.header, "th")}</thead>
        <tbody>
          {table.rows.map((cells, i) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: a row has no identity but its place
            <Fragment key={i}>{row(cells, "td")}</Fragment>
          ))}
        </tbody>
      </table>
    </div>
  );
}
