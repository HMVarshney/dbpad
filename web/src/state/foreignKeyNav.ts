import type { ForeignKeyJump } from "../components/foreignKeys";
import { findProfile, openTableTab, type EditorTab } from "./store";
import { runTableTab } from "./runner";

/**
 * Opens a table tab on the jump's table, filtered by `column = value` (the WHERE text). Always a new tab, so the
 * tab the user came from stays as it was. Foreign keys exist on Postgres only, so the table is a Postgres table.
 */
export function followForeignKey(editorTab: EditorTab, jump: ForeignKeyJump): void {
  const profile = findProfile(editorTab.profileId);
  if (!profile) return;
  const { tab } = openTableTab(profile, editorTab.database || profile.database, {
    objectKind: "table", schema: jump.schema, name: jump.table,
  }, { where: jump.where });
  void runTableTab(tab);
}
