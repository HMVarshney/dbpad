import { describe, expect, it } from "vitest";
import {
  aiAccessNeedsReadOnlyUser, chosenReadOnlyUser, describeSaveFailure, readOnlyUserNeedsCheck, effectiveAiAccess, mcpSetupCommand, planSave, readOnlyPasswordChange, runSavePlan, aiAccessTexts, aiFieldsForKind, describeReadOnlyTest,
  type SaveStep, readOnlyUserWarning,
} from "./aiAccess";

const personal = { needsCheck: false, isShared: false, savedAiAccess: false, wantedAiAccess: false, readOnlyPassword: undefined };

describe("the AI access switch", () => {
  it.each(["postgres", "clickhouse", "redis", "s3"] as const)("works for %s, and production needs a read-only user", (kind) => {
    const settings = { kind, prod: false, aiUsesMainUser: true, readOnlyUser: "" };
    expect(effectiveAiAccess(settings, true)).toBe(true);
    expect(effectiveAiAccess({ ...settings, prod: true }, true)).toBe(false);
    expect(effectiveAiAccess({ ...settings, prod: true, readOnlyUser: "reader" }, true)).toBe(true);
  });

  it("cannot be on for production without a read-only user", () => {
    for (const readOnlyUser of ["", "   "]) {
      expect(aiAccessNeedsReadOnlyUser({ kind: "postgres", prod: true, aiUsesMainUser: true, readOnlyUser })).toBe(true);
      expect(effectiveAiAccess({ kind: "postgres", prod: true, aiUsesMainUser: true, readOnlyUser }, true)).toBe(false);
    }
    expect(effectiveAiAccess({ kind: "clickhouse", prod: true, aiUsesMainUser: false, readOnlyUser: "reader" }, true)).toBe(true);
  });

  it("can use the connection's own user outside production", () => {
    const development = { kind: "postgres" as const, prod: false, aiUsesMainUser: true, readOnlyUser: "reader" };
    expect(effectiveAiAccess({ ...development, readOnlyUser: "" }, true)).toBe(true);
    expect(effectiveAiAccess({ ...development, readOnlyUser: "" }, false)).toBe(false);
    expect(chosenReadOnlyUser(development)).toBe("");
    // marking the connection as production brings the typed user back
    expect(chosenReadOnlyUser({ ...development, prod: true })).toBe("reader");
  });

  it("does not fall back to the own user when a read-only user was chosen but not entered", () => {
    expect(effectiveAiAccess({ kind: "postgres", prod: false, aiUsesMainUser: false, readOnlyUser: " " }, true)).toBe(false);
  });
});

describe("readOnlyPasswordChange", () => {
  const untouched = {
    kind: "postgres" as const, readOnlyUser: "reader", readOnlyPassword: "", removeReadOnlyPassword: false, hasSavedPassword: true, isShared: false,
  };

  it("keeps, replaces or removes on request", () => {
    expect(readOnlyPasswordChange(untouched)).toBeUndefined();
    expect(readOnlyPasswordChange({ ...untouched, readOnlyPassword: "new" })).toBe("new");
    expect(readOnlyPasswordChange({ ...untouched, removeReadOnlyPassword: true })).toBe("");
  });

  it("deletes the saved password once the connection has no read-only user", () => {
    expect(readOnlyPasswordChange({ ...untouched, readOnlyUser: "  " })).toBe("");
    expect(readOnlyPasswordChange({ ...untouched, readOnlyUser: "", hasSavedPassword: false, readOnlyPassword: "typed" })).toBeUndefined();
    expect(readOnlyPasswordChange({ ...untouched, readOnlyUser: "", isShared: true })).toBeUndefined();
  });
});

describe("changing the kind in the form", () => {
  const original = { kind: "postgres" as const, aiUsesMainUser: false, readOnlyUser: "reader", aiAccess: true };

  it("starts the AI fields empty, and brings them back for the saved kind", () => {
    expect(aiFieldsForKind("s3", original)).toEqual({ aiUsesMainUser: true, readOnlyUser: "", aiAccess: false });
    expect(aiFieldsForKind("postgres", original)).toEqual({ aiUsesMainUser: false, readOnlyUser: "reader", aiAccess: true });
  });

  it("never keeps a password saved for another kind", () => {
    const changed = {
      kind: "s3" as const, savedKind: "postgres" as const, readOnlyUser: "EXAMPLEKEYID", readOnlyPassword: "",
      removeReadOnlyPassword: false, hasSavedPassword: true, isShared: false,
    };
    expect(readOnlyPasswordChange(changed)).toBe("");
    expect(readOnlyPasswordChange({ ...changed, readOnlyPassword: "typed" })).toBe("typed");
    expect(readOnlyPasswordChange({ ...changed, savedKind: "s3" })).toBeUndefined();
  });
});

describe("wording per kind", () => {
  it("speaks of keys for S3 and of ACL users for Redis", () => {
    expect(aiAccessTexts("s3").userField).toBe("Read-only access key ID");
    expect(aiAccessTexts("s3").sameUserHint).toContain("inside this connection's folder");
    expect(aiAccessTexts("redis").userHint).toContain("ACL user");
    expect(aiAccessTexts("s3").userHint).toContain("can't check");
    expect(describeSaveFailure({ savedSteps: ["saveProfile"], unsavedSteps: ["savePassword"] }, "locked", "s3"))
      .toBe("Saved: the connection. Not saved: the read-only secret access key. locked");
  });
});

describe("planSave", () => {
  it("saves the profile, then the password, then turns access on", () => {
    expect(planSave({ ...personal, wantedAiAccess: true, readOnlyPassword: "secret" })).toEqual(["saveProfile", "savePassword", "enableAccess"]);
  });

  it("turns access off first", () => {
    expect(planSave({ ...personal, savedAiAccess: true, readOnlyPassword: "" })).toEqual(["disableAccess", "saveProfile", "savePassword"]);
  });

  it("keeps access off until a changed user is checked", () => {
    expect(planSave({ ...personal, savedAiAccess: true, wantedAiAccess: true, needsCheck: true })).toEqual(["disableAccess", "saveProfile", "enableAccess"]);
    expect(planSave({ ...personal, savedAiAccess: true, wantedAiAccess: true })).toEqual(["saveProfile", "enableAccess"]);
  });

  it("checks a new user, password or server, and nothing without a read-only user", () => {
    const stored = { host: "db", port: 5432, readOnlyUser: "reader" };
    expect(readOnlyUserNeedsCheck(stored, stored, true, false)).toBe(false);
    expect(readOnlyUserNeedsCheck(stored, stored, false, false)).toBe(true);
    expect(readOnlyUserNeedsCheck(stored, stored, true, true)).toBe(true);
    expect(readOnlyUserNeedsCheck({ ...stored, host: "other" }, stored, true, false)).toBe(true);
    expect(readOnlyUserNeedsCheck({ ...stored, port: 5433 }, stored, true, false)).toBe(true);
    expect(readOnlyUserNeedsCheck({ ...stored, readOnlyUser: "writer" }, stored, true, false)).toBe(true);
    expect(readOnlyUserNeedsCheck({ ...stored, readOnlyUser: "" }, undefined, false, false)).toBe(false);
  });

  it("sends nothing about access that stays off", () => {
    expect(planSave(personal)).toEqual(["saveProfile"]);
  });

  it("never writes a shared connection's profile", () => {
    expect(planSave({ ...personal, isShared: true, wantedAiAccess: true, readOnlyPassword: "secret" })).toEqual(["savePassword", "enableAccess"]);
    expect(planSave({ ...personal, isShared: true, savedAiAccess: true })).toEqual(["disableAccess"]);
  });
});

describe("runSavePlan", () => {
  const steps: SaveStep[] = ["saveProfile", "savePassword", "enableAccess"];

  it.each(steps)("stops at a failing %s and reports what was saved", async (failingStep) => {
    const performed: SaveStep[] = [];
    const outcome = await runSavePlan(steps, async (step) => {
      if (step === failingStep) throw new Error("nope");
      performed.push(step);
    });
    expect(outcome.savedSteps).toEqual(performed);
    expect(outcome.savedSteps).toEqual(steps.slice(0, steps.indexOf(failingStep)));
    expect(outcome.unsavedSteps).toEqual(steps.slice(steps.indexOf(failingStep)));
    expect(outcome.failure).toBeInstanceOf(Error);
  });

  it("reports a full save", async () => {
    expect(await runSavePlan(steps, async () => undefined)).toEqual({ savedSteps: steps, unsavedSteps: [] });
  });

  it("describes a partial save, and only the error when nothing was saved", () => {
    expect(describeSaveFailure({ savedSteps: ["saveProfile"], unsavedSteps: ["savePassword", "enableAccess"] }, "Keychain locked"))
      .toBe("Saved: the connection. Not saved: the read-only password, turning AI access on. Keychain locked");
    expect(describeSaveFailure({ savedSteps: [], unsavedSteps: steps }, "name is taken")).toBe("name is taken");
  });
});

it("quotes the program path in the setup command", () => {
  expect(mcpSetupCommand({ command: "/Applications/My Apps/dbpad.app/Contents/MacOS/dbpad-mcp", arguments: [] }))
    .toBe('claude mcp add --scope user dbpad -- "/Applications/My Apps/dbpad.app/Contents/MacOS/dbpad-mcp"');
});

it("names the team file in the setup command", () => {
  expect(mcpSetupCommand({ command: "/a/dbpad-mcp", arguments: ["-shared-profiles", "/team files/$x.yaml"] }))
    .toBe('claude mcp add --scope user dbpad -- "/a/dbpad-mcp" -shared-profiles "/team files/\\$x.yaml"');
});

describe("readOnlyUserWarning", () => {
  it("names what the user can change, or why it could not be checked", () => {
    expect(readOnlyUserWarning("reader", { checked: true, canChange: [] })).toBeUndefined();
    expect(readOnlyUserWarning("reader", { checked: false, canChange: [] })).toBeUndefined();
    expect(readOnlyUserWarning("writer", { checked: true, canChange: ["create tables in public"] })?.message).toContain("• create tables in public");
    expect(readOnlyUserWarning("reader", { checked: false, canChange: [], message: "timeout" })?.message).toContain("timeout");
  });
});

describe("describeReadOnlyTest", () => {
  const connected = { ok: true as const, serverVersion: "16", latencyMs: 9 };
  it("says whether the user connects and can only read", () => {
    expect(describeReadOnlyTest("postgres", { ok: false, message: "wrong password" })).toEqual({ text: "Read-only user: wrong password" });
    expect(describeReadOnlyTest("postgres", { ...connected, readOnlyCheck: { checked: true, canChange: [] } })).toEqual({ text: "Read-only user: connected in 9 ms · can only read" });
    expect(describeReadOnlyTest("redis", { ...connected, readOnlyCheck: { checked: true, canChange: ["a", "b"] } }).warning).toBe("It can write: a; b");
    expect(describeReadOnlyTest("postgres", { ...connected, readOnlyCheck: { checked: false, canChange: [], message: "timeout" } }).warning).toContain("timeout");
    expect(describeReadOnlyTest("s3", connected).warning).toContain("can't check");
  });
});
