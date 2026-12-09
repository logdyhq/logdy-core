import { StoredMessage } from "./types";

/**
 * Persistent buffer for log messages received by the Web UI.
 *
 * Historically these were kept in `localStorage` (see #13), one key per message,
 * which caps the whole origin at ~5MB and made the UI throw `QuotaExceededError`
 * on busy streams - in turn breaking settings saves. Buffered logs now live in
 * IndexedDB, which has a much larger quota and does not compete with the small
 * preferences we keep in `localStorage`.
 *
 * The API is asynchronous because IndexedDB is. Call sites that do not need the
 * result (message arriving on the socket) can simply fire and forget; failures
 * are logged and never bubble up into the rendering path.
 */

export const LOG_DB_NAME = "logdy-logs";
export const LOG_STORE_NAME = "messages";
export const LOG_ID_INDEX = "id";
export const LEGACY_LS_PREFIX = "logdy_logs_";

const DB_VERSION = 1;
const MAX_QUOTA_RETRIES = 3;

export type LogEntry = StoredMessage & { seq?: number };

export interface LogStorageOptions {
    dbName?: string;
    /** Injectable for tests; pass `null` to force the localStorage fallback. */
    indexedDB?: IDBFactory | null;
    localStorage?: globalThis.Storage | null;
}

export const isQuotaExceededError = (e: unknown): boolean => {
    if (!e || typeof e !== "object") {
        return false;
    }

    const err = e as { name?: string; code?: number };
    return (
        err.name === "QuotaExceededError" ||
        err.name === "NS_ERROR_DOM_QUOTA_REACHED" ||
        err.code === 22 ||
        err.code === 1014
    );
};

/**
 * Runs `write`, evicting the oldest entries and retrying when the browser
 * reports that we ran out of storage. Exported so the retry policy can be
 * tested without having to fill an actual IndexedDB quota.
 */
export const retryOnQuotaExceeded = async <T>(
    write: () => Promise<T>,
    evict: () => Promise<boolean>,
    maxAttempts: number = MAX_QUOTA_RETRIES,
): Promise<T> => {
    let attempt = 0;

    for (;;) {
        try {
            return await write();
        } catch (e) {
            if (!isQuotaExceededError(e) || attempt >= maxAttempts) {
                throw e;
            }

            attempt++;
            // no space left to reclaim - retrying would spin forever
            const evicted = await evict();
            if (!evicted) {
                throw e;
            }
        }
    }
};

const requestToPromise = <T>(req: IDBRequest<T>): Promise<T> =>
    new Promise((resolve, reject) => {
        req.onsuccess = () => resolve(req.result);
        req.onerror = () => reject(req.error);
    });

const transactionDone = (tx: IDBTransaction): Promise<void> =>
    new Promise((resolve, reject) => {
        tx.oncomplete = () => resolve();
        tx.onerror = () => reject(tx.error);
        tx.onabort = () => reject(tx.error ?? new Error("transaction aborted"));
    });

/**
 * IndexedDB stores values with the structured clone algorithm, which rejects
 * Proxies. The UI hands us Vue reactive objects (row.msg is a proxy), so every
 * entry is reduced to plain data before it is written. Log messages are
 * JSON-derived, which makes this round trip lossless for everything we store.
 */
export const toPlainEntry = <T>(entry: T): T => {
    if (entry === null || typeof entry !== "object") {
        return entry;
    }

    try {
        return JSON.parse(JSON.stringify(entry)) as T;
    } catch {
        return entry;
    }
};

/**
 * Fire-and-forget persistence: buffered log bookkeeping must never surface as
 * an unhandled rejection or break rendering.
 */
export const background = (op: Promise<unknown>): void => {
    op.catch(e => console.warn("Buffered logs: persistence error", e));
};

const safeParse = (raw: string | null): LogEntry | undefined => {
    if (!raw) {
        return undefined;
    }

    try {
        const parsed = JSON.parse(raw) as LogEntry;
        return parsed && typeof parsed === "object" ? parsed : undefined;
    } catch {
        return undefined;
    }
};

export class LogStorage {
    private dbName: string;
    private idb: IDBFactory | null;
    private ls: globalThis.Storage | null;
    private dbPromise?: Promise<IDBDatabase>;
    private fallbackMode = false;
    private migrated = false;
    private readonly fbOrderKey = LEGACY_LS_PREFIX + "__order";

    constructor(opts: LogStorageOptions = {}) {
        this.dbName = opts.dbName ?? LOG_DB_NAME;
        this.idb = opts.indexedDB === undefined ? (typeof indexedDB === "undefined" ? null : indexedDB) : opts.indexedDB;
        this.ls = opts.localStorage === undefined ? (typeof localStorage === "undefined" ? null : localStorage) : opts.localStorage;
    }

    /**
     * Opens the database and moves any buffered logs left in `localStorage`
     * over to IndexedDB. Safe to call multiple times, and never throws: if
     * IndexedDB is unavailable we transparently keep using `localStorage`.
     */
    async init(): Promise<void> {
        try {
            const db = await this.database();
            await this.migrateFromLocalStorage(db);
        } catch (e) {
            console.warn("Buffered logs: IndexedDB unavailable, falling back to localStorage", e);
            this.fallbackMode = true;
        }
    }

    isUsingFallback(): boolean {
        return this.fallbackMode;
    }

    private get fallback(): boolean {
        return this.fallbackMode;
    }

    private get orderKey(): string {
        return this.fbOrderKey;
    }

    private fallbackOrder(): string[] {
        try {
            const raw = this.ls?.getItem(this.orderKey);
            const parsed = raw ? JSON.parse(raw) : [];
            return Array.isArray(parsed) ? parsed.filter((v): v is string => typeof v === "string") : [];
        } catch {
            return [];
        }
    }

    private fallbackSetOrder(ids: string[]): void {
        this.ls?.setItem(this.orderKey, JSON.stringify(ids));
    }

    private fallbackItemKey(id: string): string {
        return LEGACY_LS_PREFIX + id;
    }

    private fallbackPut(entry: StoredMessage): void {
        if (!this.ls) {
            return;
        }

        const id = entry.id!;
        this.ls.setItem(this.fallbackItemKey(id), JSON.stringify(entry));

        const order = this.fallbackOrder();
        if (!order.includes(id)) {
            order.push(id);
            this.fallbackSetOrder(order);
        }
    }

    private fallbackLoad(): StoredMessage[] {
        const result: StoredMessage[] = [];
        for (const id of this.fallbackOrder()) {
            const raw = this.ls?.getItem(this.fallbackItemKey(id));
            if (!raw) {
                continue;
            }
            const parsed = safeParse(raw);
            if (parsed) {
                result.push(parsed);
            }
        }
        return result;
    }

    private fallbackCount(): number {
        return this.fallbackOrder().filter(id => this.ls?.getItem(this.fallbackItemKey(id)) != null).length;
    }

    private fallbackRemove(ids: string[]): void {
        if (!this.ls || ids.length === 0) {
            return;
        }

        const removing = new Set(ids);
        removing.forEach(id => this.ls!.removeItem(this.fallbackItemKey(id)));
        this.fallbackSetOrder(this.fallbackOrder().filter(id => !removing.has(id)));
    }

    private fallbackRemoveOldest(n: number): number {
        const order = this.fallbackOrder().filter(id => this.ls?.getItem(this.fallbackItemKey(id)) != null);
        const victims = order.slice(0, Math.max(0, n));
        this.fallbackRemove(victims);
        return victims.length;
    }

    private async database(): Promise<IDBDatabase> {
        if (!this.dbPromise) {
            this.dbPromise = this.openDatabase();
        }

        return this.dbPromise;
    }

    private openDatabase(): Promise<IDBDatabase> {
        return new Promise((resolve, reject) => {
            if (!this.idb) {
                reject(new Error("IndexedDB is not available"));
                return;
            }

            let req: IDBOpenDBRequest;
            try {
                req = this.idb.open(this.dbName, DB_VERSION);
            } catch (e) {
                reject(e);
                return;
            }

            req.onupgradeneeded = () => {
                const db = req.result;
                if (!db.objectStoreNames.contains(LOG_STORE_NAME)) {
                    const store = db.createObjectStore(LOG_STORE_NAME, { keyPath: "seq", autoIncrement: true });
                    store.createIndex(LOG_ID_INDEX, "id", { unique: true });
                }
            };

            req.onsuccess = () => resolve(req.result);
            req.onerror = () => reject(req.error);
            req.onblocked = () => reject(new Error("IndexedDB upgrade blocked by another tab"));
        });
    }

    private async migrateFromLocalStorage(db: IDBDatabase): Promise<number> {
        if (this.migrated || !this.ls) {
            return 0;
        }
        this.migrated = true;

        const keys: string[] = [];
        for (let i = 0; i < this.ls.length; i++) {
            const key = this.ls.key(i);
            if (key && key.startsWith(LEGACY_LS_PREFIX) && key !== this.orderKey) {
                keys.push(key);
            }
        }

        if (keys.length === 0) {
            return 0;
        }

        // legacy keys are `<timestamp>` (optionally `<timestamp>.<n>`), so
        // sorting them lexicographically preserves the delivery order
        keys.sort();

        const entries: LogEntry[] = [];
        for (const key of keys) {
            const entry = safeParse(this.ls.getItem(key));
            if (entry) {
                const id = entry.message?.id ?? entry.id ?? key.substring(LEGACY_LS_PREFIX.length);
                entries.push({ ...entry, id });
            }
        }

        if (entries.length > 0) {
            try {
                const tx = db.transaction(LOG_STORE_NAME, "readwrite");
                const store = tx.objectStore(LOG_STORE_NAME);
                const existing = store.index(LOG_ID_INDEX);

                for (const entry of entries) {
                    // keep a message that is already in IndexedDB (written by a
                    // concurrent tab) untouched, but do not reorder anything
                    const found = existing.getKey(entry.id!);
                    found.onsuccess = () => {
                        if (found.result === undefined) {
                            store.add(entry);
                        }
                    };
                }

                await transactionDone(tx);
            } catch (e) {
                if (!isQuotaExceededError(e)) {
                    throw e;
                }
                console.warn("Buffered logs: not all localStorage logs could be migrated", e);
            }
        }

        // only drop the old keys once they are safely stored elsewhere
        for (const key of keys) {
            this.ls.removeItem(key);
        }

        return entries.length;
    }

    private async withQuotaRetry<T>(write: () => Promise<T>): Promise<T> {
        return retryOnQuotaExceeded(write, async () => {
            const removed = await this.evictOldestEntries(Math.max(1, Math.ceil((await this.count()) * 0.1)));
            return removed > 0;
        });
    }

    /** Deletes the `n` oldest buffered messages. Returns how many were removed. */
    async evictOldestEntries(n: number): Promise<number> {
        if (this.fallback) {
            return this.fallbackRemoveOldest(n);
        }

        const db = await this.database();
        return new Promise<number>((resolve, reject) => {
            let removed = 0;
            const tx = db.transaction(LOG_STORE_NAME, "readwrite");
            const cursorReq = tx.objectStore(LOG_STORE_NAME).openCursor();

            cursorReq.onsuccess = () => {
                const cursor = cursorReq.result;
                if (!cursor || removed >= n) {
                    return;
                }
                cursor.delete();
                removed++;
                cursor.continue();
            };

            tx.oncomplete = () => resolve(removed);
            tx.onerror = () => reject(tx.error);
            tx.onabort = () => reject(tx.error);
        });
    }

    async load(): Promise<StoredMessage[]> {
        if (this.fallback) {
            return this.fallbackLoad();
        }

        const db = await this.database();
        return new Promise<StoredMessage[]>((resolve, reject) => {
            const result: StoredMessage[] = [];
            const tx = db.transaction(LOG_STORE_NAME, "readonly");
            const cursorReq = tx.objectStore(LOG_STORE_NAME).openCursor();

            cursorReq.onsuccess = () => {
                const cursor = cursorReq.result;
                if (!cursor) {
                    return;
                }
                result.push(cursor.value as StoredMessage);
                cursor.continue();
            };

            tx.oncomplete = () => resolve(result);
            tx.onerror = () => reject(tx.error);
            tx.onabort = () => reject(tx.error);
        });
    }

    async count(): Promise<number> {
        if (this.fallback) {
            return this.fallbackCount();
        }

        const db = await this.database();
        const tx = db.transaction(LOG_STORE_NAME, "readonly");
        return requestToPromise(tx.objectStore(LOG_STORE_NAME).count());
    }

    protected async putEntry(entry: StoredMessage): Promise<void> {
        const plain = toPlainEntry(entry);

        if (this.fallback) {
            this.fallbackPut(plain);
            return;
        }

        await this.withQuotaRetry(() => this.writeEntry(plain));
    }

    /** Performs the actual IndexedDB write; `protected` so tests can inject quota failures. */
    protected async writeEntry(entry: StoredMessage): Promise<void> {
        const db = await this.database();
        return new Promise<void>((resolve, reject) => {
            const tx = db.transaction(LOG_STORE_NAME, "readwrite");
            const store = tx.objectStore(LOG_STORE_NAME);
            const found = store.index(LOG_ID_INDEX).getKey(entry.id!);

            found.onsuccess = () => {
                if (found.result === undefined) {
                    store.add(entry);
                } else {
                    // keep the original position in the buffer on update
                    store.put({ ...entry, seq: found.result as number });
                }
            };

            tx.oncomplete = () => resolve();
            tx.onerror = () => reject(tx.error);
            tx.onabort = () => reject(tx.error ?? new Error("transaction aborted"));
        });
    }

    async add(item: StoredMessage, id?: string): Promise<void> {
        const entryId = id ?? item.id ?? `${Date.now()}`;
        await this.putEntry({ ...item, id: entryId });
    }

    async update(id: string, item: StoredMessage): Promise<void> {
        await this.putEntry({ ...item, id });
    }

    async getOne(id: string): Promise<StoredMessage | undefined> {
        if (this.fallback) {
            const raw = this.ls?.getItem(this.fallbackItemKey(id));
            return raw ? safeParse(raw) : undefined;
        }

        const db = await this.database();
        const tx = db.transaction(LOG_STORE_NAME, "readonly");
        const found = await requestToPromise(tx.objectStore(LOG_STORE_NAME).index(LOG_ID_INDEX).get(id));
        return (found as StoredMessage | undefined) ?? undefined;
    }

    async remove(id: string): Promise<void> {
        await this.removeMany([id]);
    }

    async removeMany(ids: string[]): Promise<void> {
        if (ids.length === 0) {
            return;
        }

        if (this.fallback) {
            this.fallbackRemove(ids);
            return;
        }

        const db = await this.database();
        await new Promise<void>((resolve, reject) => {
            const tx = db.transaction(LOG_STORE_NAME, "readwrite");
            const store = tx.objectStore(LOG_STORE_NAME);
            const index = store.index(LOG_ID_INDEX);

            for (const id of ids) {
                const found = index.getKey(id);
                found.onsuccess = () => {
                    if (found.result !== undefined) {
                        store.delete(found.result as number);
                    }
                };
            }

            tx.oncomplete = () => resolve();
            tx.onerror = () => reject(tx.error);
            tx.onabort = () => reject(tx.error);
        });
    }

    async removeAll(): Promise<void> {
        if (this.fallback) {
            this.fallbackRemove(this.fallbackOrder());
            return;
        }

        const db = await this.database();
        await new Promise<void>((resolve, reject) => {
            const tx = db.transaction(LOG_STORE_NAME, "readwrite");
            tx.objectStore(LOG_STORE_NAME).clear();
            tx.oncomplete = () => resolve();
            tx.onerror = () => reject(tx.error);
            tx.onabort = () => reject(tx.error);
        });
    }

    async removeFirst(count: number = 1): Promise<void> {
        await this.evictOldestEntries(count);
    }

    /** Test/maintenance helper: wipes the whole database. */
    async destroy(): Promise<void> {
        const db = this.dbPromise ? await this.dbPromise.catch(() => undefined) : undefined;
        db?.close();
        this.dbPromise = undefined;

        if (!this.idb) {
            return;
        }

        await new Promise<void>((resolve, reject) => {
            const req = this.idb!.deleteDatabase(this.dbName);
            req.onsuccess = () => resolve();
            req.onerror = () => reject(req.error);
            req.onblocked = () => resolve();
        });
    }
}

export const logStorage = new LogStorage();
