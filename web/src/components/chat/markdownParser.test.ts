import { describe, expect, it } from "vitest";
import { isSqlBlock, parseInline, parseMarkdown, type Block, type Inline } from "./markdownParser";

const plainText = (nodes: Inline[]): string => nodes.map((node) => ("children" in node ? plainText(node.children) : node.text)).join("");
const kindsOf = (nodes: Inline[]) => nodes.map((node) => node.kind);

describe("inline text", () => {
  it("reads bold, italic, code and their combination", () => {
    expect(kindsOf(parseInline("a **b** *c* `d` _e_ __f__"))).toEqual(["text", "bold", "text", "italic", "text", "code", "text", "italic", "text", "bold"]);
    expect(parseInline("***x***")).toEqual([{ kind: "bold", children: [{ kind: "italic", children: [{ kind: "text", text: "x" }] }] }]);
  });

  it("leaves snake_case names, multiplication and SQL stars alone", () => {
    for (const source of ["user_id and order_items_v2", "a_b_c", "2 * 3 * 4", "count(*), sum(*)", "SELECT * FROM a, b*c*d"]) {
      expect(parseInline(source)).toEqual([{ kind: "text", text: source }]);
    }
  });

  it("keeps unmatched delimiters as text", () => {
    for (const source of ["a ** b", "**open", "`open", "``a`", "[label](", "![x"]) expect(plainText(parseInline(source))).toBe(source);
  });

  it("does not read formatting inside code", () => {
    expect(parseInline("`a **b** [c](d)`")).toEqual([{ kind: "code", text: "a **b** [c](d)" }]);
  });
});

describe("untrusted text", () => {
  it("keeps an image as its source text", () => {
    const source = "![secret](https://example.com/p.png?data=1)";
    expect(parseInline(source)).toEqual([{ kind: "text", text: source }]);
    expect(parseInline("[![a](https://example.com/i.png)](https://example.com)").every((node) => node.kind === "text")).toBe(true);
  });

  it("writes a link as its label and address", () => {
    expect(parseInline("see [the docs](https://example.com/a)")).toEqual([{ kind: "text", text: "see the docs (https://example.com/a)" }]);
    expect(plainText(parseInline("[click](javascript:alert)"))).toBe("click (javascript:alert)");
  });

  it("keeps HTML as text", () => {
    const source = '<img src=x onerror="alert(1)"><script>alert(2)</script><a href="https://example.com">x</a>';
    expect(parseMarkdown(source)).toEqual([{ kind: "paragraph", content: [{ kind: "text", text: source }] }]);
  });

  it("only ever produces text, code, bold and italic nodes", () => {
    const attacks = "<https://example.com> [a]: https://example.com\n\n<iframe></iframe>\n\n[a][a] **![x](y)** <!-- c -->";
    const kinds = new Set<string>();
    const walk = (nodes: Inline[]) => nodes.forEach((node) => { kinds.add(node.kind); if ("children" in node) walk(node.children); });
    for (const block of parseMarkdown(attacks)) if (block.kind === "paragraph") walk(block.content);
    expect([...kinds].filter((kind) => !["text", "code", "bold", "italic"].includes(kind))).toEqual([]);
  });
});

describe("blocks", () => {
  it("reads headings, paragraphs and rules", () => {
    expect(parseMarkdown("## Title ##\n\ntext\nmore\n\n---").map((block) => block.kind)).toEqual(["heading", "paragraph", "rule"]);
  });

  it("reads fenced code, also unclosed while streaming", () => {
    expect(parseMarkdown("```sql\nSELECT 1\n```")).toEqual([{ kind: "code", language: "sql", text: "SELECT 1", closed: true }]);
    expect(parseMarkdown("```sql\nSELECT **1**")).toEqual([{ kind: "code", language: "sql", text: "SELECT **1**", closed: false }]);
    expect(parseMarkdown("```")).toEqual([{ kind: "code", language: "", text: "", closed: false }]);
  });

  it("reads lists nested one level", () => {
    const [list, ordered] = parseMarkdown("- a\n  - b\n    - c\n- d\n\n3. e\n4. f") as Extract<Block, { kind: "list" }>[];
    expect(list.items).toHaveLength(2);
    expect(list.items[0].sublist?.items.map((item) => plainText(item.content))).toEqual(["b", "c"]);
    expect([ordered.ordered, ordered.start, ordered.items.length]).toEqual([true, 3, 2]);
  });

  it("reads tables with escaped pipes and uneven rows", () => {
    const [table] = parseMarkdown("| a | b |\n|:--|--:|\n| 1 \\| 2 |\n| 3 | 4 | 5 |") as Extract<Block, { kind: "table" }>[];
    expect(table.header.map(plainText)).toEqual(["a", "b"]);
    expect(table.rows.map((row) => row.map(plainText))).toEqual([["1 | 2", ""], ["3", "4"]]);
  });

  it("does not throw on odd input", () => {
    for (const source of ["", "\n\n\n", "|", "|\n|-|", "#", "- ", "1.", "\u0000\u2028", "> quote", "**__*_`[(![", "\\"]) {
      expect(() => parseMarkdown(source)).not.toThrow();
    }
  });
});

describe("SQL blocks", () => {
  it("takes tagged and query-like untagged blocks once closed", () => {
    const block = (language: string, text: string, closed = true) => ({ language, text, closed });
    expect(isSqlBlock(block("sql", "DELETE FROM t"))).toBe(true);
    expect(isSqlBlock(block("", "  with a as (select 1) select * from a"))).toBe(true);
    expect(isSqlBlock(block("", "selection = 1"))).toBe(false);
    expect(isSqlBlock(block("python", "select()"))).toBe(false);
    expect(isSqlBlock(block("sql", "SELECT 1", false))).toBe(false);
  });
});

describe("long input", () => {
  const repeated = ["[", "![", "](", "*a ", "**", "_a ", "`", "`` ` ", "|", "#", "(", "[a](", "<", "\\"];

  it("stays fast on text full of openers", () => {
    const started = performance.now();
    for (const piece of repeated) parseMarkdown(piece.repeat(40_000));
    parseMarkdown("- a\n".repeat(20_000));
    parseMarkdown(`- a\n${"\n".repeat(50_000)}b`);
    parseMarkdown(`${"|a".repeat(5000)}|\n${"|-".repeat(5000)}|\n${"|x|\n".repeat(5000)}`);
    parseMarkdown(`-${" ".repeat(50_000)}\u2028x`);
    parseMarkdown("*".repeat(50_000) + "a" + "*".repeat(50_000));
    expect(performance.now() - started).toBeLessThan(5000);
  });
});
