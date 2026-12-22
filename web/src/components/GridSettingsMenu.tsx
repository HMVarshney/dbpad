import { Settings } from "lucide-preact";
import { setShowColumnTypesInHeader, showColumnTypesInHeader } from "../state/gridSettings";
import { showContextMenu } from "./explorer/ContextMenu";

/** The ⚙ grid menu in the toolbar above a result grid. */
export function GridSettingsMenu() {
  return (
    <button
      class="grid-tool"
      data-testid="grid-settings"
      aria-label="Grid settings"
      title="Grid settings"
      onClick={(mouseEvent) => {
        const showTypes = showColumnTypesInHeader.peek();
        showContextMenu(mouseEvent, [{
          label: `${showTypes ? "✓" : "\u2003"} Show column types in header`,
          onSelect: () => setShowColumnTypesInHeader(!showTypes),
        }]);
      }}
    >
      <Settings size={14} />
    </button>
  );
}
