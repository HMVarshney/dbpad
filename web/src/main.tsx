import { render } from "preact";
import "@fontsource-variable/inter";
import "@fontsource-variable/jetbrains-mono";
import "./index.css";
import { App } from "./App";
import { installTheme } from "./state/theme";
import { installFormatShortcut } from "./components/format/formatCommand";

installTheme();
installFormatShortcut();
// Load the bundled fonts before the first render: the grid sizes columns by
// measuring text, which would use the fallback font if measured too early.
const bundledFontsLoaded = Promise.all([
  document.fonts.load('13px "Inter Variable"'),
  document.fonts.load('600 13px "Inter Variable"'),
  document.fonts.load('13px "JetBrains Mono Variable"'),
]);
const fontLoadTimeout = new Promise((resolveTimeout) => setTimeout(resolveTimeout, 1500));
void Promise.race([bundledFontsLoaded, fontLoadTimeout]).finally(() => {
  render(<App />, document.getElementById("app")!);
});
