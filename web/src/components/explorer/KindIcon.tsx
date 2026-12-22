import {
  BookOpen, Braces, Database, Eye, Folder, Hash, Layers, Link, Server, Sigma, SquareFunction, SquareTerminal, Table2,
  TableProperties, Zap,
} from "lucide-preact";
import type { ComponentType } from "preact";
import type { ObjectKind } from "../../types";

type IconComponent = ComponentType<{ size?: number; class?: string }>;

const KIND_ICONS: Record<ObjectKind, { icon: IconComponent; color: string }> = {
  table: { icon: Table2, color: "text-hue-blue" },
  partitioned_table: { icon: TableProperties, color: "text-hue-blue" },
  partition: { icon: Table2, color: "text-hue-blue/70" },
  view: { icon: Eye, color: "text-hue-purple" },
  materialized_view: { icon: Layers, color: "text-hue-purple" },
  foreign_table: { icon: Link, color: "text-hue-teal" },
  sequence: { icon: Hash, color: "text-fg-muted" },
  function: { icon: SquareFunction, color: "text-hue-amber" },
  procedure: { icon: SquareTerminal, color: "text-hue-amber" },
  aggregate: { icon: Sigma, color: "text-hue-amber" },
  trigger_function: { icon: Zap, color: "text-hue-amber" },
  type: { icon: Braces, color: "text-hue-green" },
  dictionary: { icon: BookOpen, color: "text-hue-orange" },
};

export function KindIcon({ kind, size = 13 }: { kind: ObjectKind; size?: number }) {
  const { icon: Icon, color } = KIND_ICONS[kind];
  return <Icon size={size} class={`shrink-0 ${color}`} />;
}

export function DatabaseIcon({ size = 13 }: { size?: number }) {
  return <Database size={size} class="shrink-0 text-fg-muted" />;
}

export function SchemaIcon({ size = 13 }: { size?: number }) {
  return <Folder size={size} class="shrink-0 text-fg-muted" />;
}

export function ServerIcon({ size = 13 }: { size?: number }) {
  return <Server size={size} class="shrink-0 text-fg-muted" />;
}
