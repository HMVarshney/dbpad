import { mkdirSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import { DEFAULT_FORMAT_SETTINGS, formatSqlText, type FormatDialect } from "./formatSql";
import { layoutSql } from "./sqlLayout";
import { lexSql } from "./sqlTokens";

const GOLDEN_ROOT = join(dirname(fileURLToPath(import.meta.url)), "golden");
const DIALECT_FOLDERS: ReadonlyArray<{ folder: string; dialect: FormatDialect }> = [
  { folder: "postgres", dialect: "postgresql" },
  { folder: "clickhouse", dialect: "clickhouse" },
];

/**
 * Goldens where DataGrip's output is a parse-failure artefact (one keyword per line, clauses glued to the FROM line).
 * dbpad deliberately lays these out sanely instead; each entry says why. They are checked for safety only.
 */
const KNOWN_DEVIATIONS: Readonly<Record<string, string>> = {
  "clickhouse/28-alter-update": "DataGrip does not parse ALTER TABLE … UPDATE and prints ALTER / TABLE / events on separate lines",
  "clickhouse/29-alter-delete": "DataGrip does not parse ALTER TABLE … DELETE and prints ALTER / TABLE / events on separate lines",
  "clickhouse/37-format": "DataGrip puts FORMAT and its argument on separate lines",
  "clickhouse/38-settings": "DataGrip glues SETTINGS onto the FROM line here but breaks it after SETTINGS elsewhere",
  "clickhouse/39-settings-after-order": "DataGrip puts the first setting on a line of its own below SETTINGS",
  "clickhouse/40-final-sample-settings": "DataGrip puts the first setting on a line of its own below SETTINGS",
};

/** DataGrip re-indents PL/pgSQL bodies; dbpad keeps dollar-quoted bodies byte-identical, so the expected body is the input's. */
function withOriginalDollarBodies(inputText: string, expectedText: string, dialect: FormatDialect): string {
  const inputBodies = lexSql(inputText, dialect).tokens.filter((token) => token.kind === "dollarQuoted").map((token) => inputText.slice(token.start, token.end));
  const expectedTokens = lexSql(expectedText, dialect).tokens.filter((token) => token.kind === "dollarQuoted");
  let result = "";
  let copiedUpTo = 0;
  expectedTokens.forEach((token, tokenIndex) => {
    result += expectedText.slice(copiedUpTo, token.start) + (inputBodies[tokenIndex] ?? "");
    copiedUpTo = token.end;
  });
  return result + expectedText.slice(copiedUpTo);
}

let totalMatched = 0;
let totalChecked = 0;

for (const { folder, dialect } of DIALECT_FOLDERS) {
  const directory = join(GOLDEN_ROOT, folder);
  const names = readdirSync(directory).filter((fileName) => fileName.endsWith(".in.sql")).map((fileName) => fileName.replace(/\.in\.sql$/, "")).sort();
  describe(`golden ${folder}`, () => {
    for (const name of names) {
      const inputText = readFileSync(join(directory, `${name}.in.sql`), "utf8");
      const goldenText = readFileSync(join(directory, `${name}.out.sql`), "utf8");
      const expectedText = withOriginalDollarBodies(inputText, goldenText, dialect);
      const deviation = KNOWN_DEVIATIONS[`${folder}/${name}`];

      it(`${name}${deviation ? " (known deviation)" : ""}`, () => {
        const outcome = formatSqlText(inputText, dialect, DEFAULT_FORMAT_SETTINGS);
        expect(outcome.ok, outcome.ok ? "" : outcome.reason).toBe(true);
        if (deviation) return;
        totalChecked += 1;
        const actualText = layoutSql(inputText, dialect, DEFAULT_FORMAT_SETTINGS) + "\n";
        // Debugging aid: GOLDEN_DUMP_DIR=<dir> writes actual outputs so they can be diffed against golden/.
        if (process.env.GOLDEN_DUMP_DIR) {
          mkdirSync(join(process.env.GOLDEN_DUMP_DIR, folder), { recursive: true });
          writeFileSync(join(process.env.GOLDEN_DUMP_DIR, folder, `${name}.out.sql`), actualText);
        }
        if (actualText === expectedText) totalMatched += 1;
        expect(actualText).toBe(expectedText);
      });

      it(`${name} is idempotent`, () => {
        const once = layoutSql(inputText, dialect, DEFAULT_FORMAT_SETTINGS);
        const twice = layoutSql(once, dialect, DEFAULT_FORMAT_SETTINGS);
        expect(twice).toBe(once);
      });
    }
  });
}

describe("golden summary", () => {
  it("reports the exact-match count", () => {
    console.log(`golden exact matches: ${totalMatched}/${totalChecked} (excluding ${Object.keys(KNOWN_DEVIATIONS).length} known deviations)`);
  });
});
