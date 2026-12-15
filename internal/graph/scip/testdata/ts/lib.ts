/** Returns two copies of value. */
/* 🚀 */ export function pair<T>(value: T): [T, T] { return [value, value]; }

/** Internal until the export clause. */
function internal(): number { return 1; }
export { internal as alias };

/** Stores a count. */
export class Counter {
    /** Returns the count. */
    value(): number { return 1; }
}
