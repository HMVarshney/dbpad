const BADGE_STYLES: Record<string, { label: string; className: string }> = {
  string: { label: "str", className: "bg-hue-green/20 text-hue-green" },
  hash: { label: "hash", className: "bg-hue-blue/20 text-hue-blue" },
  list: { label: "list", className: "bg-hue-amber/20 text-hue-amber" },
  set: { label: "set", className: "bg-hue-purple/20 text-hue-purple" },
  zset: { label: "zset", className: "bg-hue-pink/20 text-hue-pink" },
  stream: { label: "strm", className: "bg-hue-orange/20 text-hue-orange" },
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
