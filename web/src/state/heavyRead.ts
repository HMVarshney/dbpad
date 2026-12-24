/** Asks before a query that would read very many rows of a production ClickHouse server. */
import { estimateRead } from "../api";
import type { ReadEstimate } from "../types";
import { confirmDialog } from "./dialogs";
import { describeRows, mayReadEverything } from "./heavyReadRules";
import { editorTabs, findProfile, type EditorTab } from "./store";
import { statementKey } from "./tabModel";

export const HEAVY_READ_ROWS = 1_000_000_000;
const MAX_ESTIMATED_STATEMENTS = 20;
/** Statements the user already agreed to, until the app restarts. */
const agreedStatements = new Set<string>();

/** False = the user chose not to run them. A failed estimate never holds a query back. */
export async function confirmHeavyReads(editorTab: EditorTab, statementTexts: readonly string[]): Promise<boolean> {
  const profile = findProfile(editorTab.profileId);
  if (profile?.kind !== "clickhouse" || !profile.prod) return true;
  const database = editorTab.database;
  const agreementKey = (statementText: string) => `${profile.id}\n${database}\n${statementKey(statementText)}`;
  const candidates = statementTexts
    .filter((statementText) => mayReadEverything(statementText) && !agreedStatements.has(agreementKey(statementText)))
    .slice(0, MAX_ESTIMATED_STATEMENTS);
  if (candidates.length === 0) return true;
  const estimates = await Promise.all(candidates.map(async (statementText) => {
    const tables = await estimateRead(profile.id, database, statementText.trim().replace(/;$/, "")).catch((): ReadEstimate[] => []);
    return { statementText, tables, rows: tables.reduce((total, table) => total + table.rows, 0) };
  }));
  const heavy = estimates.filter((estimate) => estimate.rows >= HEAVY_READ_ROWS);
  if (heavy.length > 0) {
    const largest = heavy.reduce((left, right) => (right.rows > left.rows ? right : left));
    const tableNames = [...new Set(largest.tables.map((table) => `${table.database}.${table.table}`))];
    const confirmed = await confirmDialog({
      title: "Run this large query?",
      message: `${heavy.length > 1 ? `${heavy.length} statements read very many rows. The largest` : "It"} may read about ${describeRows(largest.rows)} rows from `
        + `${tableNames.slice(0, 3).join(", ")}${tableNames.length > 3 ? " and others" : ""} on ${profile.name}, a production connection. A tighter WHERE on the sorting key reads less.`,
      confirmLabel: "Run anyway",
      destructive: true,
    });
    if (!confirmed) return false;
    for (const estimate of heavy) agreedStatements.add(agreementKey(estimate.statementText));
  }
  // the tab may have been closed or switched to another database meanwhile
  return editorTabs.peek().includes(editorTab) && editorTab.database === database;
}
