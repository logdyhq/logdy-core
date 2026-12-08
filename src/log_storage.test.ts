import { describe, it, expect, beforeEach } from "vitest";
import { IDBFactory } from "fake-indexeddb";
import {
    LEGACY_LS_PREFIX,
    LogStorage,
    isQuotaExceededError,
    retryOnQuotaExceeded,
    toPlainEntry,
} from "./log_storage";
import { StoredMessage } from "./types";

const message = (id: string, content: string = `line ${id}`): StoredMessage => ({
    id,
    message: {
        id,
        log_type: 1,
        content,
        is_json: false,
        ts: 1700000000000,
    },
});

class FakeLocalStorage {
    private items = new Map<string, string>();

    get length(): number {
        return this.items.size;
    }

    key(i: number): string | null {
        return Array.from(this.items.keys())[i] ?? null;
    }

    getItem(k: string): string | null {
        return this.items.get(k) ?? null;
    }

    setItem(k: string, v: string): void {
        this.items.set(k, String(v));
    }

    removeItem(k: string): void {
        this.items.delete(k);
    }

    clear(): void {
        this.items.clear();
    }

    keys(): string[] {
        return Array.from(this.items.keys());
    }
}

const asStorage = (ls: FakeLocalStorage): Storage => ls as unknown as Storage;

let dbCounter = 0;
const newDbName = () => `test-logs-${++dbCounter}`;

const newStorage = (ls?: FakeLocalStorage) =>
    new LogStorage({
        dbName: newDbName(),
        indexedDB: new IDBFactory(),
        localStorage: ls ? asStorage(ls) : null,
    });

describe("log_storage: isQuotaExceededError", () => {
    it("recognises the browser quota errors", () => {
        expect(isQuotaExceededError({ name: "QuotaExceededError" })).toBe(true);
        expect(isQuotaExceededError({ name: "NS_ERROR_DOM_QUOTA_REACHED" })).toBe(true);
        expect(isQuotaExceededError({ code: 22 })).toBe(true);
        expect(isQuotaExceededError({ code: 1014 })).toBe(true);
    });

    it("ignores unrelated errors", () => {
        expect(isQuotaExceededError(undefined)).toBe(false);
        expect(isQuotaExceededError(null)).toBe(false);
        expect(isQuotaExceededError("boom")).toBe(false);
        expect(isQuotaExceededError({ name: "AbortError" })).toBe(false);
        expect(isQuotaExceededError(new Error("nope"))).toBe(false);
    });
});

describe("log_storage: retryOnQuotaExceeded", () => {
    const quotaError = () => Object.assign(new Error("quota"), { name: "QuotaExceededError" });

    it("returns the value when the write succeeds", async () => {
        const evict = async () => true;
        await expect(retryOnQuotaExceeded(async () => "ok", evict)).resolves.toBe("ok");
    });

    it("evicts and retries when the quota is hit", async () => {
        let calls = 0;
        let evictions = 0;
        const write = async () => {
            calls++;
            if (calls === 1) {
                throw quotaError();
            }
            return "ok";
        };

        await expect(retryOnQuotaExceeded(write, async () => { evictions++; return true; })).resolves.toBe("ok");
        expect(calls).toBe(2);
        expect(evictions).toBe(1);
    });

    it("does not retry unrelated errors", async () => {
        let calls = 0;
        const write = async () => {
            calls++;
            throw new Error("boom");
        };

        await expect(retryOnQuotaExceeded(write, async () => true)).rejects.toThrow("boom");
        expect(calls).toBe(1);
    });

    it("gives up after the attempt limit", async () => {
        let calls = 0;
        const write = async () => {
            calls++;
            throw quotaError();
        };

        await expect(retryOnQuotaExceeded(write, async () => true, 2)).rejects.toThrow("quota");
        expect(calls).toBe(3); // initial attempt + 2 retries
    });

    it("gives up when nothing can be evicted", async () => {
        let calls = 0;
        const write = async () => {
            calls++;
            throw quotaError();
        };

        await expect(retryOnQuotaExceeded(write, async () => false)).rejects.toThrow("quota");
        expect(calls).toBe(1);
    });
});

describe("log_storage: IndexedDB backend", () => {
    let storage: LogStorage;

    beforeEach(() => {
        storage = newStorage();
    });

    it("stores and loads messages in insertion order", async () => {
        await storage.init();
        await storage.add(message("b"));
        await storage.add(message("a"));
        await storage.add(message("c"));

        const loaded = await storage.load();
        expect(loaded.map(m => m.message.id)).toEqual(["b", "a", "c"]);
        expect(storage.isUsingFallback()).toBe(false);
    });

    it("updates a message in place and keeps its position", async () => {
        await storage.init();
        await storage.add(message("a"));
        await storage.add(message("b"));
        await storage.add(message("c"));

        await storage.add({ ...message("b"), starred: true });

        const loaded = await storage.load();
        expect(loaded.map(m => m.message.id)).toEqual(["a", "b", "c"]);
        expect(loaded[1].starred).toBe(true);
    });

    it("update() creates the entry when it is missing", async () => {
        await storage.init();
        await storage.update("x", { ...message("x"), opened: true });

        const loaded = await storage.load();
        expect(loaded).toHaveLength(1);
        expect(loaded[0].opened).toBe(true);
    });

    it("update() keeps the original position", async () => {
        await storage.init();
        await storage.add(message("a"));
        await storage.add(message("b"));

        await storage.update("a", { ...message("a"), opened: true });

        const loaded = await storage.load();
        expect(loaded.map(m => m.message.id)).toEqual(["a", "b"]);
        expect(loaded[0].opened).toBe(true);
    });

    it("counts entries", async () => {
        await storage.init();
        expect(await storage.count()).toBe(0);
        await storage.add(message("a"));
        await storage.add(message("b"));
        expect(await storage.count()).toBe(2);
    });

    it("gets a single entry by id", async () => {
        await storage.init();
        await storage.add(message("a"));
        await storage.add(message("b"));

        expect((await storage.getOne("b"))?.message.id).toBe("b");
        expect(await storage.getOne("missing")).toBeUndefined();
    });

    it("removes a single entry and a batch of entries", async () => {
        await storage.init();
        await storage.add(message("a"));
        await storage.add(message("b"));
        await storage.add(message("c"));
        await storage.add(message("d"));

        await storage.remove("b");
        expect((await storage.load()).map(m => m.message.id)).toEqual(["a", "c", "d"]);

        await storage.removeMany(["a", "missing", "c"]);
        expect((await storage.load()).map(m => m.message.id)).toEqual(["d"]);
    });

    it("removes the oldest entries first", async () => {
        await storage.init();
        for (const id of ["a", "b", "c", "d"]) {
            await storage.add(message(id));
        }

        await storage.removeFirst(2);

        expect((await storage.load()).map(m => m.message.id)).toEqual(["c", "d"]);
    });

    it("reports how many entries an eviction removed", async () => {
        await storage.init();
        for (const id of ["a", "b", "c"]) {
            await storage.add(message(id));
        }

        await expect(storage.evictOldestEntries(10)).resolves.toBe(3);
        await expect(storage.evictOldestEntries(1)).resolves.toBe(0);
        expect(await storage.count()).toBe(0);
    });

    it("clears everything", async () => {
        await storage.init();
        await storage.add(message("a"));
        await storage.add(message("b"));

        await storage.removeAll();

        expect(await storage.load()).toEqual([]);
        expect(await storage.count()).toBe(0);
    });

    it("survives a reopen", async () => {
        const dbName = newDbName();
        const factory = new IDBFactory();

        const first = new LogStorage({ dbName, indexedDB: factory });
        await first.init();
        await first.add(message("a"));
        await first.add(message("b"));

        const second = new LogStorage({ dbName, indexedDB: factory });
        await second.init();

        expect((await second.load()).map(m => m.message.id)).toEqual(["a", "b"]);
    });
});

describe("log_storage: quota handling", () => {
    class QuotaStorage extends LogStorage {
        failures = 0;

        protected override async writeEntry(entry: StoredMessage): Promise<void> {
            if (this.failures > 0) {
                this.failures--;
                throw Object.assign(new Error("quota"), { name: "QuotaExceededError" });
            }

            return super.writeEntry(entry);
        }
    }

    it("evicts the oldest messages and retries the write", async () => {
        const storage = new QuotaStorage({ dbName: newDbName(), indexedDB: new IDBFactory(), localStorage: null });
        await storage.init();

        for (const id of ["a", "b", "c", "d", "e"]) {
            await storage.add(message(id));
        }

        storage.failures = 1;
        await storage.add(message("f"));

        const ids = (await storage.load()).map(m => m.message.id);
        // 10% of 5 entries = 1 evicted, the new entry is stored
        expect(ids).toEqual(["b", "c", "d", "e", "f"]);
    });

    it("propagates the error when eviction cannot free space", async () => {
        const storage = new QuotaStorage({ dbName: newDbName(), indexedDB: new IDBFactory(), localStorage: null });
        await storage.init();

        storage.failures = 10;
        await expect(storage.add(message("a"))).rejects.toThrow("quota");
        expect(await storage.count()).toBe(0);
    });
});

describe("log_storage: localStorage migration", () => {
    it("moves legacy buffered logs into IndexedDB in order", async () => {
        const ls = new FakeLocalStorage();
        ls.setItem(`${LEGACY_LS_PREFIX}1001`, JSON.stringify(message("a")));
        ls.setItem(`${LEGACY_LS_PREFIX}1002`, JSON.stringify(message("b")));
        ls.setItem(`${LEGACY_LS_PREFIX}1002.1`, JSON.stringify(message("c")));
        ls.setItem("logdy_layout_main", "layout-payload");
        ls.setItem("unrelated", "keep-me");

        const storage = newStorage(ls);
        await storage.init();

        expect((await storage.load()).map(m => m.message.id)).toEqual(["a", "b", "c"]);

        // legacy log keys are gone, everything else is preserved
        expect(ls.keys()).toEqual(["logdy_layout_main", "unrelated"]);
    });

    it("uses the message id, not the storage key, as the entry id", async () => {
        const ls = new FakeLocalStorage();
        ls.setItem(`${LEGACY_LS_PREFIX}1001`, JSON.stringify(message("msg-1")));

        const storage = newStorage(ls);
        await storage.init();

        const loaded = await storage.load();
        expect(loaded).toHaveLength(1);
        expect(loaded[0].id).toBe("msg-1");
        expect(await storage.getOne("msg-1")).toBeDefined();
    });

    it("does not duplicate entries already present in IndexedDB", async () => {
        const dbName = newDbName();
        const factory = new IDBFactory();
        const ls = new FakeLocalStorage();

        const first = new LogStorage({ dbName, indexedDB: factory, localStorage: asStorage(ls) });
        await first.init();
        await first.add(message("a"));

        // a second tab still has the legacy key lying around
        ls.setItem(`${LEGACY_LS_PREFIX}1001`, JSON.stringify(message("a")));
        ls.setItem(`${LEGACY_LS_PREFIX}1002`, JSON.stringify(message("b")));

        const second = new LogStorage({ dbName, indexedDB: factory, localStorage: asStorage(ls) });
        await second.init();

        expect((await second.load()).map(m => m.message.id)).toEqual(["a", "b"]);
    });

    it("leaves localStorage alone when there is nothing to migrate", async () => {
        const ls = new FakeLocalStorage();
        ls.setItem("unrelated", "keep-me");

        const storage = newStorage(ls);
        await storage.init();

        expect(ls.keys()).toEqual(["unrelated"]);
        expect(await storage.load()).toEqual([]);
    });
});

describe("log_storage: localStorage fallback", () => {
    it("keeps working when IndexedDB is not available", async () => {
        const ls = new FakeLocalStorage();
        const storage = new LogStorage({ dbName: newDbName(), indexedDB: null, localStorage: asStorage(ls) });

        await storage.init();
        expect(storage.isUsingFallback()).toBe(true);

        await storage.add(message("a"));
        await storage.add(message("b"));
        expect(await storage.count()).toBe(2);

        await storage.remove("a");
        expect((await storage.load()).map(m => m.message.id)).toEqual(["b"]);

        await storage.removeAll();
        expect(await storage.load()).toEqual([]);
    });
});

describe("log_storage: plain data conversion", () => {
    it("converts a proxy wrapped entry into plain data", async () => {
        const storage = newStorage();
        await storage.init();

        const target = message("a");
        const proxied = new Proxy(target, {
            get(obj, prop, receiver) {
                return Reflect.get(obj, prop, receiver);
            },
        });

        // structured clone (used by IndexedDB) rejects proxies
        expect(() => structuredClone(proxied)).toThrow();

        await storage.add(proxied);

        const loaded = await storage.load();
        expect(loaded).toHaveLength(1);
        expect(loaded[0].message.id).toBe("a");
    });

    it("updates through a proxy wrapped message", async () => {
        const storage = newStorage();
        await storage.init();
        await storage.add(message("a"));

        const proxied = new Proxy({ ...message("a"), opened: true }, {});
        await storage.update("a", proxied);

        const loaded = await storage.load();
        expect(loaded[0].opened).toBe(true);
        expect(loaded).toHaveLength(1);
    });

    it("toPlainEntry leaves primitives alone and copies objects", () => {
        expect(toPlainEntry("text")).toBe("text");
        expect(toPlainEntry(undefined)).toBeUndefined();

        const original = { a: 1, nested: { b: 2 } };
        const copy = toPlainEntry(original);
        expect(copy).toEqual(original);
        expect(copy).not.toBe(original);
        expect(copy.nested).not.toBe(original.nested);
    });
});
