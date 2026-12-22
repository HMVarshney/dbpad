const BADGE_STYLES: Record<string, { label: string; className: string }> = {
  string: { label: "str", className: "bg-emerald-500/20 text-emerald-300" },
  hash: { label: "hash", className: "bg-sky-500/20 text-sky-300" },
  list: { label: "list", className: "bg-amber-500/20 text-amber-300" },
  set: { label: "set", className: "bg-violet-500/20 text-violet-300" },
  zset: { label: "zset", className: "bg-pink-500/20 text-pink-300" },
  stream: { label: "strm", className: "bg-orange-500/20 text-orange-300" },
};

/** The small type tag in front of a key in the tree and in search results. */
export function RedisKeyBadge({ keyType }: { keyType: string }) {
  const style = BADGE_STYLES[keyType] ?? { label: keyType.slice(0, 4), className: "bg-bg-3 text-fg-muted" };
  return (
    <span
      class={`inline-block w-[30px] shrink-0 rounded px-0.5 text-center text-[9px] font-semibold uppercase leading-[14px] ${style.className}`}
      data-testid="redis-type-badge" title={keyType}
    >{style.label}</span>
  );
}
