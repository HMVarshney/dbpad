import { SquareTerminal } from "lucide-preact";
import { useMemo } from "preact/hooks";
import { CopyButton } from "./CopyButton";
import { isSqlBlock, parseMarkdown, type Block, type Inline, type ListBlock } from "./markdownParser";

type OpenInConsole = (mouseEvent: MouseEvent, sqlText: string) => void;

// everything is rendered as Preact text nodes: never HTML, links or images (see markdownParser.ts)
function InlineNodes({ nodes }: { nodes: Inline[] }) {
  return (
    <>
      {nodes.map((node, nodeIndex) => {
        switch (node.kind) {
          case "text": return node.text;
          case "code": return <code key={nodeIndex} class="rounded bg-bg-3 px-1 font-mono text-[12px]">{node.text}</code>;
          case "bold": return <strong key={nodeIndex} class="font-semibold"><InlineNodes nodes={node.children} /></strong>;
          case "italic": return <em key={nodeIndex}><InlineNodes nodes={node.children} /></em>;
        }
      })}
    </>
  );
}

function ListNodes({ list }: { list: ListBlock }) {
  const items = list.items.map((item, itemIndex) => (
    <li key={itemIndex} class="whitespace-pre-wrap">
      <InlineNodes nodes={item.content} />
      {item.sublist && <ListNodes list={item.sublist} />}
    </li>
  ));
  return list.ordered
    ? <ol class="m-0 list-decimal pl-5" start={list.start}>{items}</ol>
    : <ul class="m-0 list-disc pl-5">{items}</ul>;
}

function BlockNode({ block, onOpenInConsole }: { block: Block; onOpenInConsole: OpenInConsole }) {
  switch (block.kind) {
    case "paragraph":
      return <p class="m-0 whitespace-pre-wrap"><InlineNodes nodes={block.content} /></p>;
    case "heading":
      return (
        <div role="heading" aria-level={block.level} class={`font-semibold ${block.level <= 2 ? "text-[15px]" : ""}`}>
          <InlineNodes nodes={block.content} />
        </div>
      );
    case "rule":
      return <hr class="border-line" />;
    case "list":
      return <ListNodes list={block} />;
    case "table":
      return (
        <div class="overflow-x-auto">
          <table class="border-collapse text-[12px]">
            <thead>
              <tr>
                {block.header.map((cell, columnIndex) => (
                  <th key={columnIndex} class="border border-line bg-panel px-2 py-1 text-left font-semibold"><InlineNodes nodes={cell} /></th>
                ))}
              </tr>
            </thead>
            <tbody>
              {block.rows.map((row, rowIndex) => (
                <tr key={rowIndex}>
                  {row.map((cell, columnIndex) => (
                    <td key={columnIndex} class="border border-line px-2 py-1 align-top"><InlineNodes nodes={cell} /></td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      );
    case "code":
      return (
        <div class="overflow-hidden rounded border border-line bg-field" data-testid="chat-code">
          <div class="flex items-center justify-between border-b border-line pl-2 pr-1">
            <span class="text-[11px] text-fg-muted">{block.language}</span>
            <span class="flex items-center">
              {isSqlBlock(block) && (
                <button
                  type="button" class="btn !px-1.5 !py-0.5 text-[11px] text-fg-muted" data-testid="chat-open-console"
                  title="Opens a new console with this text; nothing is run"
                  onClick={(mouseEvent) => onOpenInConsole(mouseEvent, block.text)}
                ><SquareTerminal size={12} /> Open in console</button>
              )}
              <CopyButton text={block.text} />
            </span>
          </div>
          <pre class="m-0 overflow-x-auto p-2 font-mono text-[12px]">{block.text}</pre>
        </div>
      );
  }
}

export function Markdown({ text, onOpenInConsole }: { text: string; onOpenInConsole: OpenInConsole }) {
  const blocks = useMemo(() => parseMarkdown(text), [text]);
  return (
    <div class="space-y-2 break-words">
      {blocks.map((block, blockIndex) => <BlockNode key={blockIndex} block={block} onOpenInConsole={onOpenInConsole} />)}
    </div>
  );
}
