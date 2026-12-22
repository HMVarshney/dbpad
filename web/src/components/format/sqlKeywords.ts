/** Word lists for the layout engine. All words are lower case. */

/** Words that are keywords wherever they appear in an expression (after a dot they are names). */
export const ALWAYS_KEYWORDS: ReadonlySet<string> = new Set([
  "and", "or", "not", "in", "is", "null", "like", "ilike", "between", "exists", "as", "distinct", "asc", "desc", "nulls",
  "similar", "escape", "over", "on", "using", "by", "true", "false", "unbounded", "preceding", "following", "lateral",
]);

/** Words after which an opening parenthesis is separated by a space (everything else before `(` is a call or a type). */
export const SPACE_BEFORE_PAREN_WORDS: ReadonlySet<string> = new Set([
  "in", "and", "or", "not", "on", "using", "values", "as", "exists", "by", "over", "from", "where", "select", "then", "else",
  "when", "case", "between", "union", "join", "set", "returning", "distinct", "having", "like", "ilike", "is", "except",
  "intersect", "unique", "key", "check", "default", "conflict", "lateral", "codec", "all", "any_", "into", "to", "with",
]);

/** Words that put a following `-`/`+` in unary position. */
export const BEFORE_UNARY_WORDS: ReadonlySet<string> = new Set([
  "select", "where", "and", "or", "not", "when", "then", "else", "by", "in", "between", "values", "case", "having", "limit",
  "offset", "on", "set", "return", "returning", "is", "like", "distinct", "all",
]);

/** PostgreSQL built-in functions that DataGrip writes in upper case. Only used for Postgres, only before `(`. */
export const POSTGRES_BUILTIN_FUNCTIONS: ReadonlySet<string> = new Set([
  "count", "sum", "avg", "min", "max", "coalesce", "nullif", "greatest", "least", "now", "lower", "upper", "abs", "round",
  "ceil", "ceiling", "floor", "length", "substring", "trim", "ltrim", "rtrim", "replace", "concat", "concat_ws", "row_number",
  "rank", "dense_rank", "percent_rank", "lag", "lead", "first_value", "last_value", "nth_value", "ntile", "cast", "extract",
  "date_trunc", "to_char", "to_date", "to_timestamp", "to_number", "array_agg", "string_agg", "json_agg", "jsonb_agg",
  "json_build_object", "jsonb_build_object", "unnest", "generate_series", "random", "position", "left", "right", "split_part",
  "md5", "age", "date_part", "array_length", "cardinality", "bool_and", "bool_or", "every", "mod", "power", "sqrt", "sign",
  "char_length", "initcap", "regexp_replace", "format", "to_jsonb", "to_json", "jsonb_set", "jsonb_extract_path",
]);

/** Standalone PostgreSQL value keywords (no parentheses). */
export const POSTGRES_VALUE_KEYWORDS: ReadonlySet<string> = new Set([
  "current_date", "current_time", "current_timestamp", "localtime", "localtimestamp", "current_user", "session_user",
]);

export const INTERVAL_UNITS: ReadonlySet<string> = new Set([
  "second", "seconds", "minute", "minutes", "hour", "hours", "day", "days", "week", "weeks", "month", "months", "quarter",
  "quarters", "year", "years", "millisecond", "microsecond", "nanosecond",
]);

/** Words that start a column constraint / attribute after the data type. */
export const CONSTRAINT_START_WORDS: ReadonlySet<string> = new Set([
  "not", "null", "default", "primary", "unique", "references", "check", "constraint", "collate", "generated", "codec",
  "materialized", "alias", "ephemeral", "comment", "ttl", "after", "identity",
]);

/** Keywords of DDL tails and column attributes (CREATE / ALTER); the column name and type never use this set. */
export const DDL_KEYWORDS: ReadonlySet<string> = new Set([
  "create", "or", "replace", "temp", "temporary", "unlogged", "global", "local", "table", "view", "materialized", "index",
  "unique", "concurrently", "if", "not", "exists", "engine", "order", "partition", "primary", "sample", "ttl", "settings",
  "comment", "to", "populate", "default", "alias", "ephemeral", "codec", "after", "constraint", "check", "references",
  "foreign", "cascade", "restrict", "collate", "generated", "always", "identity", "with", "without", "where", "include",
  "returns", "language", "function", "setof", "immutable", "stable", "volatile", "strict", "security", "definer", "invoker",
  "add", "drop", "modify", "alter", "column", "rename", "type", "granularity", "only", "inherits", "tablespace", "cluster", "database",
  "schema", "sequence", "extension", "temporary", "analyze", "truncate", "begin", "commit", "rollback", "grant",
  "revoke", "show", "describe", "use", "explain", "set", "reset", "cascade", "restrict", "vacuum", "refresh", "optimize",
  "final", "system", "detach", "attach", "rename", "exchange", "tables", "databases", "no", "action", "do", "nothing",
]);

/** Leading words of an unrecognised statement that DataGrip writes as keywords. */
export const GENERIC_LEADING_KEYWORDS: ReadonlySet<string> = new Set([
  "drop", "truncate", "table", "view", "materialized", "index", "schema", "database", "sequence", "extension", "trigger",
  "function", "if", "exists", "begin", "commit", "rollback", "set", "reset", "show", "describe", "desc", "use", "grant",
  "revoke", "explain", "analyze", "vacuum", "refresh", "optimize", "comment", "on", "to", "from", "cluster", "final",
  "temporary", "temp", "dictionary", "user", "role", "start", "transaction", "savepoint", "release", "lock", "copy", "do",
  "system", "detach", "attach", "rename", "exchange", "tables", "databases", "work", "tran", "local", "session", "cascade",
  "restrict", "only", "concurrently", "verbose", "format",
]);

/** ClickHouse words that DataGrip leaves hanging on the FROM line (they are not join starters). */
export const CLICKHOUSE_FROM_WORDS: ReadonlySet<string> = new Set([
  "final", "sample", "prewhere", "any", "all", "asof", "semi", "anti", "global", "array_",
]);

export const JOIN_HEAD_WORDS: ReadonlySet<string> = new Set(["inner", "left", "right", "full", "cross", "natural", "outer", "array"]);

export const TABLE_LEVEL_ENTRY_WORDS: ReadonlySet<string> = new Set([
  "constraint", "primary", "foreign", "unique", "check", "index", "projection", "exclude", "like",
]);

export const ALTER_ACTION_WORDS: ReadonlySet<string> = new Set([
  "add", "drop", "modify", "alter", "rename", "comment", "update", "delete", "attach", "detach", "freeze", "clear", "materialize",
  "reset", "replace", "move", "fetch", "owner", "set", "validate", "enable", "disable", "change", "cluster", "unfreeze",
]);
