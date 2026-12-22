import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

const sourceDirectory = import.meta.dirname;
const themeCss = readFileSync(join(sourceDirectory, "theme.css"), "utf8");
const [darkBlock, lightBlock] = themeCss.split(':root[data-theme="light"]');
const variablesOf = (cssBlock: string) => [...cssBlock.matchAll(/--([a-z0-9-]+):/g)].map((match) => match[1]).sort();

const componentFiles = readdirSync(sourceDirectory, { recursive: true, encoding: "utf8" })
  .filter((fileName) => /\.tsx?$/.test(fileName) && !fileName.includes(".test."));

describe("theme colours", () => {
  it("has a light value for every dark one", () => {
    expect(variablesOf(lightBlock)).toEqual(variablesOf(darkBlock));
  });

  it("has every variable the Tailwind config uses", () => {
    const configText = readFileSync(join(sourceDirectory, "../tailwind.config.js"), "utf8");
    const usedVariables = [...configText.matchAll(/themed\("([a-z0-9-]+)"\)/g)].map((match) => match[1]);
    expect(usedVariables.length).toBeGreaterThan(30);
    expect(usedVariables.filter((variableName) => !variablesOf(darkBlock).includes(variableName))).toEqual([]);
  });

  // a fixed colour is right in one theme at most; the user-chosen connection colours are the only exception
  it("is the only source of colours in components", () => {
    const fixedColour = /\b(?:bg|text|border|ring|fill|stroke|divide|outline|from|to)-(?:red|green|blue|yellow|amber|orange|sky|cyan|teal|emerald|lime|violet|purple|indigo|pink|rose|gray|zinc|slate|neutral|stone)-\d{2,3}\b|["'`]#[0-9a-fA-F]{3,8}["'`]/;
    const allowed = new Set(["state/store.ts", "components/ConnectionForm.tsx"]);
    const offenders = componentFiles.filter((fileName) => !allowed.has(fileName) && fixedColour.test(readFileSync(join(sourceDirectory, fileName), "utf8")));
    expect(offenders).toEqual([]);
  });
});
