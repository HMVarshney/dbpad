import { afterEach, describe, expect, it, vi } from "vitest";
import { streamJobEvents, streamQuery } from "./api";
import type { JobEvent, RunRequest, StreamEvent } from "./types";

afterEach(() => vi.unstubAllGlobals());

/** Answers each fetch with the next round; every round but the last names the stream to continue. */
function stubRounds(rounds: { body: Uint8Array | string; status?: number }[]): string[] {
  const requestedPaths: string[] = [];
  vi.stubGlobal("fetch", (path: string) => {
    requestedPaths.push(path);
    const round = rounds[requestedPaths.length - 1];
    const headers = requestedPaths.length < rounds.length ? { "X-Dbpad-Continue": "abc" } : undefined;
    return Promise.resolve(new Response(round.body as BodyInit, { status: round.status ?? 200, headers }));
  });
  return requestedPaths;
}

describe("streams in rounds (Windows)", () => {
  it("joins rounds, also when a line or a character is cut between two", async () => {
    const wholeText = new TextEncoder().encode('{"type":"rows","rows":[["é"]]}\n{"type":"rows","rows":[["b"]]}\n');
    const cut = wholeText.indexOf(0xc3) + 1;
    const requestedPaths = stubRounds([{ body: "", status: 202 }, { body: wholeText.slice(0, cut) }, { body: wholeText.slice(cut) }]);
    const received: StreamEvent[] = [];
    await streamQuery({} as RunRequest, (streamEvent) => received.push(streamEvent));
    expect(requestedPaths).toEqual(["api/query", "api/streams/abc", "api/streams/abc"]);
    expect(received).toEqual([{ type: "rows", rows: [["é"]] }, { type: "rows", rows: [["b"]] }]);
  });

  it("throws an error that comes with a later round", async () => {
    stubRounds([{ body: "", status: 202 }, { body: '{"message":"a statement is already running"}', status: 409 }]);
    await expect(streamQuery({} as RunRequest, () => undefined)).rejects.toMatchObject({ message: "a statement is already running", status: 409 });
  });

  it("reads an ordinary stream in one go, without a last line break", async () => {
    const requestedPaths = stubRounds([{ body: '{"type":"log","lines":["one"],"errorLines":0}\n{"type":"done","exitCode":0}' }]);
    const received: JobEvent[] = [];
    await streamJobEvents("job1", (jobEvent) => received.push(jobEvent));
    expect(requestedPaths).toEqual(["api/jobs/job1/events"]);
    expect(received.map((jobEvent) => jobEvent.type)).toEqual(["log", "done"]);
  });
});
