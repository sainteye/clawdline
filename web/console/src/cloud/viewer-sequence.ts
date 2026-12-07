import { bootError, type BootError } from "./cloud-config.ts";

export const SEQUENCE_KEY = "clawdline.viewer.sequence";
const SEQUENCE_BLOCK = 64;
// Where the device's sequence ceiling is reserved. Its own database, so the key store's schema
// version never has to move for it.
const SEQUENCE_DATABASE = "clawdline-viewer-sequence";
const SEQUENCE_STORE = "ceilings";
// How far below another tab's ceiling a tab may keep using its own block: half the machine's
// 1024-number replay window (`internal/domain/cloud/replay.go`), so its numbers are never old
// enough to be undecidable there.
const SEQUENCE_BEHIND = 512;
/**
 * Reserve each sequence block in one IndexedDB readwrite transaction. Tabs of one device
 * share the machine's replay window, so two tabs must never reserve overlapping numbers.
 * Local storage carries only a hint: it advances an idle tab that has fallen behind and
 * preserves the first reservation's floor when upgrading a browser from before IndexedDB.
 */
export function durableSequence(
    storage: Pick<Storage, "getItem" | "setItem">, key?: string, indexedDBValue?: IDBFactory | null
) {
    const name = key || SEQUENCE_KEY;
    const factory = indexedDBValue === undefined ? globalThis.indexedDB : indexedDBValue;
    let database: Promise<IDBDatabase> | null = null;
    let reserved = 0;
    let next: number | null = null;
    let turn: Promise<number | void> = Promise.resolve();
    function hint() {
        let raw;
        try {
            raw = storage.getItem(name);
        } catch (e) {
            throw bootError("no_sequence_store", "this browser has no durable sequence store");
        }
        const parsed = raw === null || raw === undefined ? 0 : Number(raw);
        if (!Number.isSafeInteger(parsed) || parsed < 0) {
            throw bootError("bad_sequence_store", "the stored viewer sequence is unusable");
        }
        return parsed;
    }
    function open() {
        if (!factory) return Promise.reject(bootError("no_sequence_store", "this browser has no IndexedDB for the viewer sequence"));
        if (!database) {
            database = new Promise<IDBDatabase>(function (resolve, reject) {
                const request = factory.open(SEQUENCE_DATABASE, 1);
                request.onupgradeneeded = function () {
                    if (!request.result.objectStoreNames.contains(SEQUENCE_STORE)) request.result.createObjectStore(SEQUENCE_STORE);
                };
                request.onsuccess = function () {
                    const db = request.result;
                    db.onversionchange = function () { db.close(); database = null; };
                    resolve(db);
                };
                request.onerror = function () { reject(request.error); };
            }).catch(function (e) {
                database = null;
                throw bootError("no_sequence_store", "the viewer sequence store could not be opened");
            });
        }
        return database;
    }
    /** The start of a block no other tab of this device has been or will be given. */
    async function reserve(floor: number) {
        const db = await open();
        return new Promise<number>(function (resolve, reject) {
            let tx;
            try {
                tx = db.transaction(SEQUENCE_STORE, "readwrite", { durability: "strict" });
            } catch (e) {
                database = null;
                reject(bootError("no_sequence_store", "the viewer sequence could not be reserved"));
                return;
            }
            const store = tx.objectStore(SEQUENCE_STORE);
            let start: number | null = null;
            let failure: BootError | null = null;
            const read = store.get(name);
            read.onsuccess = function () {
                const held: unknown = read.result === undefined ? 0 : read.result;
                if (typeof held !== "number" || !Number.isSafeInteger(held) || held < 0) {
                    failure = bootError("bad_sequence_store", "the stored viewer sequence is unusable");
                    tx.abort();
                    return;
                }
                start = Math.max(floor, held);
                store.put(start + SEQUENCE_BLOCK, name);
            };
            tx.oncomplete = function () {
                if (start === null) reject(failure || bootError("no_sequence_store", "the viewer sequence could not be reserved"));
                else resolve(start);
            };
            tx.onerror = tx.onabort = function () {
                reject(failure || bootError("no_sequence_store", "the viewer sequence could not be written"));
            };
        });
    }
    async function take() {
        const seen = hint();
        if (next === null || next >= reserved || seen - next > SEQUENCE_BEHIND) {
            const start = await reserve(Math.max(seen, next === null ? 0 : next));
            reserved = start + SEQUENCE_BLOCK;
            next = start;
            // Only a hint for the other tabs; what keeps numbers apart was committed above.
            try {
                if (hint() < reserved) storage.setItem(name, String(reserved));
            } catch (e) { /* the hint is advisory */ }
        }
        const value = next;
        next = value + 1;
        return value;
    }
    // One number at a time per tab, so a reservation in flight is not raced by this tab itself.
    return function nextSequence() {
        const value = turn.then(take);
        turn = value.catch(function () {});
        return value;
    };
}
