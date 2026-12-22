// Mock tables with foreign keys for the table-tab / FK-navigation tests (see mock-server.mjs).
// public.users (the "grid" table, oid 16384) <- public.orders (oid 16500) -> public.regions (oid 16600, composite key).
// orders.user_id -> users.id, and (country, region_id) -> regions(country, region_id).
// Table-tab statements (SELECT * FROM "s"."t" [WHERE ..] [ORDER BY ..], lower-cased) are answered for these three tables.
export const USERS_COLUMNS = ["id", "name", "created_at", "note"];

export const MOCK_TABLES = {
  "public.users": {
    oid: 16384,
    columns: [["id", "int8"], ["name", "text"], ["created_at", "timestamptz"], ["note", "text"]],
  },
  "public.orders": {
    oid: 16500,
    columns: [["id", "int8"], ["user_id", "int8"], ["country", "text"], ["region_id", "int4"]],
    rows: [[10, 1, "DE", 7], [11, 2, "DE", 7], [12, null, "FR", 3], [13, 1, "FR", null], [14, 3, "DE", 7]],
  },
  "public.regions": {
    oid: 16600,
    columns: [["country", "text"], ["region_id", "int4"], ["label", "text"]],
    rows: [["DE", 7, "Bavaria"], ["FR", 3, "Brittany"], ["DE", 8, "Saxony"], ["DE", 9, "O'Brien"]],
  },
  // 300 distinct names: more than the filter popover's top 100
  "public.cities": {
    oid: 16700,
    columns: [["id", "int8"], ["city", "text"], ["zone", "text"]],
    rows: Array.from({ length: 300 }, (_, index) => [index + 1, `city-${String(index + 1).padStart(3, "0")}`, index % 2 === 0 ? "east" : "west"]),
  },
};

const FOREIGN_KEYS = {
  16384: {
    outgoing: [],
    incoming: [{
      constraintName: "orders_user_id_fkey",
      source: { schema: "public", table: "orders", oid: 16500, columns: ["user_id"] },
      columns: [{ name: "id", number: 1 }],
    }],
  },
  16500: {
    outgoing: [
      { constraintName: "orders_user_id_fkey", columns: [{ name: "user_id", number: 2 }], target: { schema: "public", table: "users", oid: 16384, columns: ["id"] } },
      {
        constraintName: "orders_region_fkey", columns: [{ name: "country", number: 3 }, { name: "region_id", number: 4 }],
        target: { schema: "public", table: "regions", oid: 16600, columns: ["country", "region_id"] },
      },
    ],
    incoming: [],
  },
  16600: {
    outgoing: [],
    incoming: [{
      constraintName: "orders_region_fkey",
      source: { schema: "public", table: "orders", oid: 16500, columns: ["country", "region_id"] },
      columns: [{ name: "country", number: 1 }, { name: "region_id", number: 2 }],
    }],
  },
};

export const foreignKeyRequests = [];

export function foreignKeysFor(oid) {
  return FOREIGN_KEYS[oid] ?? { outgoing: [], incoming: [] };
}

/** `SELECT * FROM "s"."t"` plus optional clauses, as built by the table tab (already lower-cased by the caller). */
export const TABLE_TAB_PATTERN = /^select \* from "([^"]+)"\."([^"]+)"(?:\nwhere ([^\n]*))?(?:\norder by ([^\n]*))?$/i;

export function tableOrderBy(orderByText, columnNames) {
  return (orderByText ?? "").split(",").map((item) => item.trim()).filter(Boolean).map((item) => {
    const match = /^"?(\w+)"?\s*(asc|desc)?$/i.exec(item);
    return match ? { column: columnNames.indexOf(match[1].toLowerCase()), descending: match[2]?.toLowerCase() === "desc" } : { column: -1, descending: false };
  }).filter((key) => key.column >= 0);
}
