/** @type {import('tailwindcss').Config} */
export default {
  content: ["./index.html", "./src/**/*.{ts,tsx}"],
  theme: {
    extend: {
      colors: {
        bg: { 0: "#16171a", 1: "#1c1e22", 2: "#23262b", 3: "#2c3036" },
        line: "#33373d",
        fg: { DEFAULT: "#d4d7dc", muted: "#868b94" },
        accent: "#4c8dff",
        // Result grid, modelled on JetBrains New UI dark (DataGrip). Tune the grid's look here only.
        grid: {
          bg: "#1e1f22",
          // vertical lines are faint, horizontal ones barely visible (DataGrip)
          line: "#2b2d30",
          lineRow: "#232427",
          header: "#1e1f22",
          // the gutter is the grid background; only the text is muted
          gutter: "#1e1f22",
          gutterText: "#6f737a",
          text: "#bcbec4",
          null: "#6f737a",
          // numbers use the normal text colour (right-aligned only)
          number: "#bcbec4",
          boolean: "#cf8e6d",
          // selected cell and range: solid fill, no border
          selection: "#2e436e",
          selectionBorder: "#3574f0",
          gutterSelected: "#3574f040",
          inserted: "#294436",
          updated: "#2d4a33",
          deleted: "#4d2f33",
          deletedText: "#e0777f",
          keyIcon: "#e0a83a",
          linkIcon: "#6f9bf0",
          // WHERE / ORDER BY keywords
          keyword: "#cf8e6d",
          muted: "#868b94",
          pill: "#2b2d30",
        },
      },
      fontFamily: {
        sans: ["\"Inter Variable\"", "-apple-system", "BlinkMacSystemFont", "system-ui", "sans-serif"],
        mono: ["\"JetBrains Mono Variable\"", "ui-monospace", "SFMono-Regular", "Menlo", "monospace"],
      },
    },
  },
  plugins: [],
};
