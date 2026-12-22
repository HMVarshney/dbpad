import type { RedisKeyInfo } from "../../types";

/** The keys of one Redis database loaded so far (SCAN pages appended; the tree shows only what is loaded). */
export interface RedisKeyListing {
  keys: RedisKeyInfo[];
  /** Pass to the next `/redis/keys` call; "0" together with `done` means the scan finished. */
  cursor: string;
  done: boolean;
  /** State of the running / failed "Load more" request. */
  more?: { status: "loading" } | { status: "error"; message: string };
}

export const KEY_SEGMENT_SEPARATOR = ":";

export interface RedisFolder {
  /** Path of the folder including the trailing separator (`user:1:`); "" for the root. */
  prefix: string;
  /** Last segment of the path; "" for the root and for an empty segment (`a::b`). */
  name: string;
  /** Number of keys below the folder, at any depth. */
  keyCount: number;
  folders: RedisFolder[];
  leaves: RedisLeaf[];
}

export interface RedisLeaf {
  /** Last segment of the key (empty for a key ending in the separator). */
  name: string;
  keyInfo: RedisKeyInfo;
}

const naturalCollator = new Intl.Collator("en", { numeric: true, sensitivity: "base" });

function compareNames(firstName: string, secondName: string): number {
  return naturalCollator.compare(firstName, secondName) || (firstName < secondName ? -1 : firstName > secondName ? 1 : 0);
}

/** Appends a page to the keys already loaded, dropping keys seen before (SCAN may return a key more than once). */
export function mergeRedisKeyPages(loadedKeys: readonly RedisKeyInfo[], pageKeys: readonly RedisKeyInfo[]): RedisKeyInfo[] {
  const seenKeys = new Set(loadedKeys.map((keyInfo) => keyInfo.key));
  const merged = [...loadedKeys];
  for (const keyInfo of pageKeys) {
    if (seenKeys.has(keyInfo.key)) continue;
    seenKeys.add(keyInfo.key);
    merged.push(keyInfo);
  }
  return merged;
}

const treeCache = new WeakMap<readonly RedisKeyInfo[], RedisFolder>();

/**
 * Groups keys into folders by the `:` separator: `user:1:profile` is the leaf `profile` in folder `user` → `1`.
 * Folders sort before leaves, both naturally (`user:2` before `user:10`). A key that is also a prefix of other keys
 * (`user:1` and `user:1:profile`) is a leaf next to a folder of the same name. The result is cached per `keys` array,
 * so toggling a folder never rebuilds it; "Load more" produces a new array.
 */
export function buildRedisKeyTree(keys: readonly RedisKeyInfo[]): RedisFolder {
  const cachedTree = treeCache.get(keys);
  if (cachedTree) return cachedTree;
  const root: RedisFolder = { prefix: "", name: "", keyCount: 0, folders: [], leaves: [] };
  const foldersByPrefix = new Map<string, RedisFolder>([["", root]]);
  const seenKeys = new Set<string>();
  for (const keyInfo of keys) {
    if (seenKeys.has(keyInfo.key)) continue;
    seenKeys.add(keyInfo.key);
    const segments = keyInfo.key.split(KEY_SEGMENT_SEPARATOR);
    const leafName = segments[segments.length - 1];
    let parent = root;
    parent.keyCount += 1;
    let prefix = "";
    for (const folderName of segments.slice(0, -1)) {
      prefix += folderName + KEY_SEGMENT_SEPARATOR;
      let folder = foldersByPrefix.get(prefix);
      if (!folder) {
        folder = { prefix, name: folderName, keyCount: 0, folders: [], leaves: [] };
        foldersByPrefix.set(prefix, folder);
        parent.folders.push(folder);
      }
      folder.keyCount += 1;
      parent = folder;
    }
    parent.leaves.push({ name: leafName, keyInfo });
  }
  for (const folder of foldersByPrefix.values()) {
    folder.folders.sort((firstFolder, secondFolder) => compareNames(firstFolder.name, secondFolder.name));
    folder.leaves.sort((firstLeaf, secondLeaf) => compareNames(firstLeaf.name, secondLeaf.name));
  }
  treeCache.set(keys, root);
  return root;
}

const GLOB_CHARACTERS = /[*?[\]]/;

/**
 * The MATCH pattern for what the user typed in a key search: text with a glob character is used as written,
 * anything else is a substring search (`*text*`). Blank text matches everything.
 */
export function globPatternForSearch(searchText: string): string {
  const trimmedText = searchText.trim();
  if (trimmedText === "") return "*";
  return GLOB_CHARACTERS.test(trimmedText) ? trimmedText : `*${trimmedText}*`;
}

/** Entries of a database list: the databases with keys plus the profile's default index (even with no keys), by index. */
export function redisDatabaseEntries(
  databases: readonly { index: number; keys: number }[], defaultIndex: number,
): { index: number; keys: number }[] {
  const entries = databases.map((database) => ({ index: database.index, keys: database.keys }));
  if (!entries.some((entry) => entry.index === defaultIndex)) entries.push({ index: defaultIndex, keys: 0 });
  return entries.sort((firstEntry, secondEntry) => firstEntry.index - secondEntry.index);
}

/** The default database index of a profile (`database` holds it as text; empty = 0). */
export function defaultRedisDatabaseIndex(databaseText: string | undefined): number {
  const index = Number.parseInt((databaseText ?? "").trim(), 10);
  return Number.isFinite(index) && index >= 0 ? index : 0;
}
