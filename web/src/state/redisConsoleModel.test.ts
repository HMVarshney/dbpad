import { describe, expect, it } from "vitest";
import { commandsAtSelection, runnableCommandLines } from "./redisConsoleModel";

const documentText = "# warm up\nPING\n\nHGETALL user:1:profile\n  GET greeting  \n";

describe("runnableCommandLines", () => {
  it("keeps non-empty lines that are not comments, in order", () => {
    expect(runnableCommandLines(documentText)).toEqual(["PING", "HGETALL user:1:profile", "GET greeting"]);
  });
});

describe("commandsAtSelection", () => {
  it("runs the line of the cursor", () => {
    expect(commandsAtSelection(documentText, { from: 12, to: 12 })).toEqual(["PING"]);
    const secondCommandStart = documentText.indexOf("HGETALL");
    expect(commandsAtSelection(documentText, { from: secondCommandStart + 3, to: secondCommandStart + 3 })).toEqual(["HGETALL user:1:profile"]);
  });
  it("runs nothing on a blank or comment line", () => {
    expect(commandsAtSelection(documentText, { from: 2, to: 2 })).toEqual([]);
    expect(commandsAtSelection(documentText, { from: documentText.indexOf("\n\n") + 1, to: documentText.indexOf("\n\n") + 1 })).toEqual([]);
  });
  it("runs the last line without a trailing newline", () => {
    expect(commandsAtSelection("PING", { from: 4, to: 4 })).toEqual(["PING"]);
    expect(commandsAtSelection("GET a\nGET b", { from: 11, to: 11 })).toEqual(["GET b"]);
  });
  it("runs each runnable line of a selection", () => {
    expect(commandsAtSelection(documentText, { from: 0, to: documentText.indexOf("GET greeting") + 3 })).toEqual(["PING", "HGETALL user:1:profile", "GET"]);
  });
});
