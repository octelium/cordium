import { strict as assert } from "node:assert";
import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import { afterEach, beforeEach, describe, it } from "node:test";
import type { AgentBackend } from "../agent/types.ts";
import type { Logger } from "../log.ts";
import type { AgentEvent } from "../protocol/index.ts";
import { ConversationStore } from "../store/conversations.ts";
import { FileStore } from "../store/files.ts";
import { RunManager } from "./manager.ts";

const logger: Logger = {
  debug: () => {},
  info: () => {},
  warn: () => {},
  error: () => {},
  child: () => logger,
};

const noSpace = () => {
  throw new Error("ENOSPC: no space left on device");
};

describe("run manager: storage errors", { timeout: 10_000 }, () => {
  let dir: string;
  let store: ConversationStore;
  let manager: RunManager;
  let finish: (() => void)[];

  beforeEach(() => {
    dir = fs.mkdtempSync(path.join(os.tmpdir(), "cordium-agent-runs-"));
    store = new ConversationStore(path.join(dir, "conversations"));
    store.init();
    const files = new FileStore(dir);
    files.init();
    finish = [];
    const backend: AgentBackend = {
      run: async () => {
        await new Promise<void>((resolve) => finish.push(resolve));
        return { status: "completed" };
      },
      generateTitle: async () => undefined,
      forgetConversation: () => {},
      dispose: async () => {},
    };
    manager = new RunManager({
      store,
      files,
      backend,
      logger,
      maxConcurrentRuns: 1,
      generateTitles: false,
    });
  });

  afterEach(() => {
    fs.rmSync(dir, { recursive: true, force: true });
  });

  const wait = (runId: string): Promise<AgentEvent> =>
    new Promise((resolve) => {
      manager.subscribe(runId, 0, (event) => {
        if (/^run\.(completed|failed|cancelled)$/.test(event.type)) {
          setImmediate(() => resolve(event));
        }
      });
      finish.shift()!();
    });

  it("releases the slot when the message cannot be stored", async (t) => {
    const { id } = store.create();
    const run = manager.startRun(id, { text: "First" });
    const mock = t.mock.method(store, "appendMessage", noSpace);

    const event = await wait(run.id);
    assert.equal(event.type, "run.failed");
    assert.match(manager.getRun(run.id)!.error!.message, /ENOSPC/);
    const message = manager.getSnapshot(run.id)!.message!;
    assert.equal(message.status, "failed");
    assert.equal(message.blocks.at(-1)!.type, "error");
    assert.equal(manager.activeRunCount, 0);
    assert.equal(store.get(id)!.activeRunId, undefined);

    mock.mock.restore();
    const next = manager.startRun(id, { text: "Second" });
    assert.equal((await wait(next.id)).type, "run.completed");
    assert.equal(manager.activeRunCount, 0);
  });

  it("releases the slot when the conversation cannot be updated", async (t) => {
    const { id } = store.create();
    const run = manager.startRun(id, { text: "First" });
    const mock = t.mock.method(store, "update", noSpace);

    assert.equal((await wait(run.id)).type, "run.completed");
    assert.equal(manager.activeRunCount, 0);
    assert.equal(store.getMessages(id).at(-1)!.status, "completed");

    assert.throws(() => manager.startRun(id, { text: "Second" }), /ENOSPC/);
    assert.equal(manager.activeRunCount, 0);

    mock.mock.restore();
    const next = manager.startRun(id, { text: "Third" });
    assert.equal((await wait(next.id)).type, "run.completed");
  });
});
