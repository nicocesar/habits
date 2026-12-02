# One versioned table contract stores both the app's records and gcalkit's

## Context

The server owns storage (rule 4): Firestore in Datastore mode in production, a filesystem store on a laptop, both behind one interface. gcalkit needs a `gcalkit.Store` the app provides: nine typed tables with `Get`, compare-and-swap `Put`, `Delete` and single-property equality `List`, checked by `gcalkittest.TestStore`. The app's own records (users, habits, entries, push subscriptions) need almost exactly the same operations.

## Decision

`internal/kv` implements gcalkit's `Table[T]` contract once per backend (`Datastore`, `FS`) on raw rows, and `kv.NewTable[T]` adds the typing. The app's tables and gcalkit's nine tables are all instances of it. Each entity is `v` (version), `data` (JSON, unindexed) and one indexed `i_<Field>` per `Index()` entry — no composite indexes. Both backends pass gcalkit's conformance suite (`go test ./internal/kv`; the Datastore run needs the emulator).

## Considered Options

- **A hand-written store interface per record type** (as in tabular_recipes). Rejected: two storage layers to maintain, and gcalkit's would still need writing.
- **gcalkit's `docs/store-datastore.md` copied in, plus a separate app store.** Rejected for the same reason; copying also leaves no filesystem store for gcalkit in development.
- **`gcalkittest.NewMemStore` in development.** Rejected: a restart would forget Google connections while the app's records survive.

## Consequences

- The app's records use gcalkit's types (`gcalkit.Entry`, `gcalkit.Query`), re-exported as `kv.*`. A breaking change to gcalkit's Store contract touches the app's storage too.
- Every app record type declares its queryable fields in `Index()`; anything else is filtered or sorted in memory.
- The FS backend rewrites one JSON file per table on each change: fine for one person on a laptop, not a production store.
