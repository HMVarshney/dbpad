/** Colours are CSS variables with a dark and a light value (src/theme.css). */
const themed = (variableName) => `rgb(var(--${variableName}) / <alpha-value>)`;

/** @type {import('tailwindcss').Config} */
export default {
  content: ["./index.html", "./src/**/*.{ts,tsx}"],
  theme: {
    extend: {
      borderRadius: { DEFAULT: "6px", lg: "10px", xl: "12px" },
      colors: {
        // the window itself; panes float on it
        canvas: themed("canvas"),
        brand: { mint: themed("brand-mint"), blue: themed("brand-blue"), violet: themed("brand-violet") },
        // 0/1 = editor and grid surfaces, 2 = popups and dialogs, 3 = hover and pressed; panel = sidebars
        bg: { 0: themed("bg-0"), 1: themed("bg-1"), 2: themed("bg-2"), 3: themed("bg-3") },
        panel: themed("panel"),
        line: themed("line"),
        field: themed("field"),
        control: themed("control"),
        fg: { DEFAULT: themed("fg"), muted: themed("fg-muted") },
        // accent is a fill; accent-coloured text and icons use link
        accent: themed("accent"),
        link: themed("link"),
        selection: themed("selection"),
        success: themed("success"),
        // danger is text and icons; dangerSolid is a fill under white text
        danger: themed("danger"),
        dangerSolid: themed("danger-solid"),
        warning: themed("warning"),
        // object kinds and value types
        hue: {
          blue: themed("hue-blue"), purple: themed("hue-purple"), teal: themed("hue-teal"), amber: themed("hue-amber"),
          green: themed("hue-green"), orange: themed("hue-orange"), pink: themed("hue-pink"),
        },
        grid: {
          bg: themed("bg-1"),
          line: themed("grid-line"),
          lineRow: themed("grid-line-row"),
          header: themed("panel"),
          gutter: themed("bg-1"),
          gutterText: themed("grid-null"),
          text: themed("grid-text"),
          null: themed("grid-null"),
          number: themed("grid-text"),
          boolean: themed("grid-boolean"),
          selection: themed("selection"),
          selectionBorder: themed("accent"),
          gutterSelected: "rgb(var(--accent) / 0.25)",
          inserted: themed("grid-inserted"),
          updated: themed("grid-updated"),
          deleted: themed("grid-deleted"),
          deletedText: themed("danger"),
          keyIcon: themed("grid-key"),
          linkIcon: themed("link"),
          keyword: themed("syntax-keyword"),
          muted: themed("fg-muted"),
          pill: themed("pill"),
        },
      },
      boxShadow: { popup: "var(--shadow-popup)" },
      fontFamily: {
        sans: ["\"Inter Variable\"", "-apple-system", "BlinkMacSystemFont", "system-ui", "sans-serif"],
        mono: ["\"JetBrains Mono Variable\"", "ui-monospace", "SFMono-Regular", "Menlo", "monospace"],
      },
    },
  },
  plugins: [],
};
