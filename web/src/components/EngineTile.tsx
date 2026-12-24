import { ChartNoAxesColumn, Cloud, Database, Layers } from "lucide-preact";
import { profileColor } from "../state/store";
import type { Profile } from "../types";

export const ENGINES = {
  postgres: { label: "Postgres", icon: Database, tone: "bg-hue-blue/15 text-hue-blue" },
  clickhouse: { label: "ClickHouse", icon: ChartNoAxesColumn, tone: "bg-hue-amber/15 text-hue-amber" },
  redis: { label: "Redis", icon: Layers, tone: "bg-hue-orange/15 text-hue-orange" },
  s3: { label: "S3", icon: Cloud, tone: "bg-hue-teal/15 text-hue-teal" },
} as const;

export const engineLabel = (kind: Profile["kind"]): string => ENGINES[kind].label;

/** Engine icon with the connection's colour as a corner dot. */
export function EngineTile({ profile, size = 18 }: { profile: Profile; size?: number }) {
  const { icon: Icon, label, tone } = ENGINES[profile.kind];
  const color = profileColor(profile);
  const dotSize = Math.max(6, Math.round(size / 4));
  return (
    <span
      class={`relative flex shrink-0 items-center justify-center ${tone}`} title={label}
      style={{ width: size, height: size, borderRadius: Math.round(size * 0.28) }}
    >
      <Icon size={Math.round(size * 0.62)} />
      {color && (
        <span
          class="absolute -right-0.5 -top-0.5 rounded-full ring-2 ring-canvas"
          style={{ width: dotSize, height: dotSize, backgroundColor: color }}
        />
      )}
    </span>
  );
}
