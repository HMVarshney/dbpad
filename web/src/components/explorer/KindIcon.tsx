import {
  BookOpen, Braces, Database, Eye, Folder, Hash, Layers, Link, Server, Sigma, SquareFunction, SquareTerminal, Table2,
  TableProperties, Zap,
} from "lucide-preact";
import type { ComponentType } from "preact";
import type { ObjectKind } from "../../types";

type IconComponent = ComponentType<{ size?: number; class?: string }>;

const KIND_ICONS: Record<ObjectKind, { icon: IconComponent; color: string }> = {
  table: { icon: Table2, color: "text-sky-400" },
  partitioned_table: { icon: TableProperties, color: "text-sky-400" },
  partition: { icon: Table2, color: "text-sky-300/70" },
  view: { icon: Eye, color: "text-violet-400" },
  materialized_view: { icon: Layers, color: "text-violet-400" },
  foreign_table: { icon: Link, color: "text-teal-400" },
  sequence: { icon: Hash, color: "text-fg-muted" },
  function: { icon: SquareFunction, color: "text-amber-400" },
  procedure: { icon: SquareTerminal, color: "text-amber-400" },
  aggregate: { icon: Sigma, color: "text-amber-400" },
  trigger_function: { icon: Zap, color: "text-amber-400" },
  type: { icon: Braces, color: "text-emerald-400" },
  dictionary: { icon: BookOpen, color: "text-orange-400" },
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
