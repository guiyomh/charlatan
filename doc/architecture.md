# Charlatan — Technical architecture

Complements the [specification](spec.md).

## Principle

**Everything is computed before touching the database**: insertion order, row counts, ids and references. Rows are then generated and streamed in batches, without ever holding them all in memory.

## The pipeline

```
YAML ──► 1. Parse ──► 2. Compile ──► 3. Plan ──► 4. Generate ──► 5. Write ──► DB
         merged       pre-parsed     ids, order    rows           dialect
         files        expressions    dependencies  (streaming)    (batches)
```

### 1. Parse — `internal/fixture`

- Reads each YAML file separately (`go.yaml.in/yaml/v3`, keeping positions for errors such as `fixtures/order.yaml:12:5`).
- Merges tables declared across several files; two blocks with the same name are an error.
- Resolves `(template)` and `(extends tpl)`.
- Produces, for each table, a list of **blocks**: a name (`order_{1..100}`), a series shape (single, range, list, `per parent`) and raw fields.

### 2. Compile — `internal/expr`

Each value is parsed **once** and turned into an expression tree:

| Node | Example |
|---|---|
| `Literal` | `dark`, `42`, `true` |
| `Faker` | `{firstname}`, `{price:1,500}` |
| `Concat` | `'{firstname} {lastname}'` |
| `Current` | `{current}` |
| `Ref` | `@customer_12` |
| `RandomRef` | `@customer_*` |
| `ParentRef` | `@parent` |
| `Object` / `List` | JSON column |
| `Repeat` | `'{1..3}x': …` |
| `Custom` | `{ticket_class}`, a generator declared with `name (generator):` |

Evaluating an expression is `Eval(ctx *RowContext) (any, error)`. The type is preserved (bool, int, float, string, map, slice) all the way to the writer, which converts it according to the column.

Faker generators are resolved by name at compile time. An unknown name fails as soon as the YAML is loaded, before any database connection.

Custom generators are compiled first, into an `expr.Registry`: every name is registered, then every value is compiled (so generators can call each other in any order), then cycles between generators are rejected. Blocks are compiled with `Registry.Compile`. A `Custom` node points to its generator, and `Walk` enters the generator's values, so references inside a generator count in the dependency graph. `pick` and `weighted` draw with the cell's generator; `cycle` uses the row's position in its table (`Context.Row`).

### 3. Plan — `internal/plan`

1. **Dependency graph**: an `order → customer` edge for every `Ref`, `RandomRef` or `ParentRef`, including inside JSON.
2. **Topological sort** (Kahn's algorithm). On a cycle, the error shows the path (`a → b → c → a`). A self-referencing table (`parent_id`) is allowed only towards rows already planned (lower index).
3. **Row counts** for each block:
   - range or list: immediate;
   - `per parent`: only the number of children per parent is drawn, using `rng(seed, table, parentIndex)`, which is cheap.
4. **Ids**: each table gets the range `[offset+1, offset+N]`, with `offset = 0` (or `MAX(id)` in `--append` mode). Named rows (`customer_william`) have a fixed index within that range.
5. **A symbol table** `name → (table, index)`, which resolves `@customer_12` to an id without touching the database.

The plan only holds counts, ranges and compiled expressions: **its size does not depend on the number of rows**, except for `per parent` tables, which keep an array of cumulative counts (8 bytes per parent).

### 4. Generate — `internal/gen`

- Each cell has **its own random generator**, seeded with `hash(seed, table, column, index)` (FNV-1a + SplitMix64 → PCG, package `seed`). A gofakeit faker is built on that source, so adding a column does not change the others either.
- This gives three guarantees:
  - **strong determinism**: adding a table, changing `--batch-size` or the number of workers changes no data;
  - **parallelism**: N workers generate index slices, and a reorderer emits batches in order;
  - **constant memory**: rows come from an iterator (`gen.Rows`) and are sent in batches as they are generated.
- `RandomRef` draws an index in `[0, N)` of the target table with the row's generator, then maps it to an id through the plan.

### 5. Write — `internal/dialect`

Each dialect implements the ports declared in `app/ports.go`; `app` only sees these small interfaces:

```go
type SchemaReader interface {
    ReadSchema(ctx context.Context) (*schema.Schema, error)
}

type TableAdmin interface {
    CountRows(ctx context.Context, table string) (int64, error)
    MaxID(ctx context.Context, table, column string) (int64, error) // --append
}

type RowWriter interface {
    // One transaction; fn gets a BatchWriter, the dialect commits if it returns nil.
    Transaction(ctx context.Context, tables []string, fn func(BatchWriter) error) error
}

type BatchWriter interface {
    WriteBatch(ctx context.Context, table string, columns []string, rows [][]any) error
    Truncate(ctx context.Context, tables []string) error // --truncate, dependents first
}

type Confirmer interface { // implemented by internal/terminal
    ConfirmTruncate(ctx context.Context, tables []TableLoad) error
}
```

What happens around the rows (identity inserts, sequence resets) stays inside `Transaction`, so `app` knows nothing of a database's quirks.

| Dialect | Driver | Bulk insert |
|---|---|---|
| `mysql` | `go-sql-driver/mysql` | multi-row `INSERT`, split under 65,535 placeholders and half of `max_allowed_packet` |
| `postgres` | `jackc/pgx` | `COPY … FROM STDIN (FORMAT csv)` |
| `sqlserver` | `microsoft/go-mssqldb` | multi-row `INSERT` with `IDENTITY_INSERT` (bulk copy cannot keep explicit identity values) |
| `sqlite` | `modernc.org/sqlite` (pure Go) | multi-row `INSERT`, under 32,000 parameters |

Helpers shared by the `database/sql` dialects live in `dialect/sqlutil`.

## Flow of a `load` command

```
parse ─► compile ─► connect ─► introspect (columns, PK, JSON types)
      ─► mode check (empty tables / MAX(id) / truncate confirmation)
      ─► plan ─► BEGIN ─► [truncate]
      ─► for each table, in topological order: generate ═► write
      ─► reset sequences / identities (as the dialect needs) ─► COMMIT
```

- **A single transaction** when the database allows it. Any error rolls everything back, and the database returns to its initial state.
- **`--dry-run`** stops after the plan and prints row counts per table, the insertion order and a sample of rows.
- **Introspection** also validates the YAML: an unknown column or a missing primary key produces a clear error before the first insert.

## Scaffold — `internal/schema` + `internal/app/scaffold.go`

- `schema.Schema` is a shared model: tables, columns (normalized type, size, nullability, default, auto-increment), primary keys, foreign keys.
- Each dialect fills it (`information_schema`, or `PRAGMA` for SQLite).
- `scaffold` applies its heuristics (column name first, then type) and writes the YAML in topological order, commenting each field with its SQL type.

## Code organization

We keep two ideas from DDD and CQRS, and only those, to stay easy to maintain:

1. **A pure core, using the domain vocabulary** (Fixture, Block, Series, Reference, Plan, Seed). `fixture`, `expr`, `plan` and `gen` do no I/O: no database, no terminal, no network. Files are read through an `fs.FS` passed as a parameter.
2. **A thin `app` layer that separates use cases that write from those that read.** `Load` writes to the database. `Preview` (dry-run) and `Scaffold` take no writer in their parameters: they cannot modify the database, and the compiler guarantees it.

```
cmd/charlatan/          CLI (kong): parses flags, wires adapters, calls app.*
internal/
  fixture/              core: YAML parsing (from an fs.FS), merging, templates
  expr/                 core: expression compilation and evaluation
  plan/                 core: graph, topological sort, counts, ids, symbols
  gen/                  core: row generation
  seed/                 core: per-cell random generators derived from the seed
  app/
    load.go             Load(ctx, deps, opts)      — writes
    preview.go          Preview(ctx, deps, opts)   — read-only
    scaffold.go         Scaffold(ctx, deps, opts)  — read-only
    ports.go            SchemaReader, TableAdmin, RowWriter, Confirmer
  schema/               shared schema model
  dialect/              adapters: mysql/, postgres/, sqlserver/, sqlite/
  terminal/             adapter: interactive truncate confirmation
```

What we **don't do**: no command bus, no generic handlers, no domain events, no repositories, no value object for every string.

### Dependency rules

| Package | May import | May not import |
|---|---|---|
| core (`fixture`, `expr`, `plan`, `gen`, `seed`) | stdlib, `go.yaml.in/yaml/v3`, `gofakeit`, upstream core packages | `database/sql`, `net/…`, `os/exec`, `app`, `dialect`, `terminal`, `cmd` |
| `app` | core, `schema` | `dialect`, `terminal`, SQL drivers, `cmd` |
| `dialect/*`, `terminal` | `app` (for the ports), `schema`, drivers | `cmd` |
| `cmd/charlatan` | everything | — |

**Interface rule**: only create one when there are several implementations (the dialects) or when a test genuinely needs it (the confirmation). Interfaces are declared in `app/ports.go`, on the consumer side. Constructors return concrete types.

### Automated guardrails

These rules are checked in CI, not just written down here.

**1. `depguard` (in golangci-lint)** forbids imports that cross layers:

```yaml
# .golangci.yaml
version: "2"
linters:
  enable: [depguard, ireturn, interfacebloat, forbidigo]
  settings:
    depguard:
      rules:
        core:
          files:
            - "**/internal/fixture/**"
            - "**/internal/expr/**"
            - "**/internal/plan/**"
            - "**/internal/gen/**"
          deny:
            - pkg: database/sql
              desc: the core does no I/O
            - pkg: net
              desc: the core does no I/O
            - pkg: os/exec
              desc: the core does no I/O
            - pkg: github.com/guiyomh/charlatan/internal/app
              desc: the core does not depend on the app layer
            - pkg: github.com/guiyomh/charlatan/internal/dialect
              desc: the core knows nothing about databases
        app:
          files: ["**/internal/app/**"]
          deny:
            - pkg: github.com/guiyomh/charlatan/internal/dialect
              desc: app goes through the ports
            - pkg: github.com/guiyomh/charlatan/internal/terminal
              desc: app goes through the ports
            - pkg: github.com/go-sql-driver
              desc: no driver in app
            - pkg: github.com/jackc/pgx
              desc: no driver in app
            - pkg: github.com/microsoft/go-mssqldb
              desc: no driver in app
            - pkg: modernc.org/sqlite
              desc: no driver in app
        legacy:
          deny:
            - pkg: github.com/pkg/errors
              desc: use errors / fmt.Errorf("%w")
            - pkg: go.uber.org/zap
              desc: use log/slog
            - pkg: "math/rand$"
              desc: use math/rand/v2
            - pkg: io/ioutil
              desc: use os / io
    forbidigo:
      forbid:
        - pattern: ^os\.(ReadFile|Open|Create|Getenv)$
          desc: "outside the core: pass an fs.FS or an option"
```

The `forbidigo` rule only applies to the core (with a path exclusion in `issues.exclusions`). `depguard` cannot forbid the whole `os` package because `cmd` needs it, so `forbidigo` only targets the calls that do I/O.

**2. Style linters**:

- `ireturn` checks that functions return concrete types;
- `interfacebloat` keeps interfaces small (5 methods at most).

**3. An architecture test** (`internal/archtest/arch_test.go`, no dependency): it runs `go list -deps -json ./internal/...` and checks the dependency rules table above, including transitive dependencies, which `depguard` does not see. It fails with a message such as `internal/plan → internal/dialect/sqlite (via internal/schema): forbidden`.

**4. The compiler** guarantees the rest: `Preview` and `Scaffold` take no `RowWriter`, so writing from these use cases does not compile.

Anything a tool cannot check ("no needless layer", the interface rule beyond `ireturn`) is left to code review, with this document as the reference.

## Go conventions

Charlatan targets the **latest stable Go release** (1.27 at the time of writing).

### Module and tooling

- `go.mod` with `go 1.27`. Dev tools (golangci-lint, govulncheck) are declared with the `tool` directive in a **separate `tools/go.mod`**, so their many dependencies never leak into the project's module, and run via `go tool -modfile=tools/go.mod …`. goreleaser runs from its GitHub Action (or a local install), as it is too heavy to pin there.
- **[Task](https://taskfile.dev)** (`Taskfile.yml`) is the task runner: `task lint`, `task test`, `task test:integration`, `task vuln`, `task build`, and `task ci`, which runs exactly what CI runs.
- Dependabot keeps both modules and the GitHub Actions up to date.
- **golangci-lint v2** with `gofumpt`, `goimports`, `errorlint`, `wrapcheck`, `contextcheck`, `sloglint`, `usestdlibvars`, `modernize`, `gosec`.
- `go vet` and `govulncheck` in CI.

### Standard library first

| Need | Choice |
|---|---|
| Logging | `log/slog` (text in a terminal, JSON with `--log-format=json`) |
| Errors | `fmt.Errorf("…: %w", err)`, `errors.Join`, `errors.Is/As` |
| Files | `os.ReadFile`, `io/fs` (fixtures are read through an `fs.FS`, so they can be tested with `fstest.MapFS`) |
| Randomness | `math/rand/v2` with a per-row `PCG` source |
| Collections | `slices`, `maps`, `cmp`, built-in `min`/`max`, `for i := range n` |
| Assertions | `testing` + `github.com/google/go-cmp` |

### Idioms

- **Iterators (`iter.Seq`)** for streaming: `gen.Rows(table) iter.Seq2[[]any, error]` yields rows, and the writer consumes them in batches with `for row, err := range …`. No channels exposed in APIs.
- **Generics** where they avoid duplication (batches, worker reorderer), nowhere else.
- **`context.Context`** as the first parameter of anything doing I/O. Ctrl+C cleanly cancels the transaction (`signal.NotifyContext`).
- **Concurrency** with `sync.WaitGroup.Go` and `errgroup` (with `SetLimit` for workers).
- **Typed errors** for cases the user needs to understand (`*fixture.Error` with file, line and column; `*plan.CycleError` with the path), and sentinel errors (`ErrTableNotEmpty`, `ErrConfirmationRequired`).
- **Small interfaces, defined on the consumer side.** Constructors return concrete types.
- **No global state.** The faker, logger and config are passed explicitly, with no `init()` and no mutable package variables.
- **Short, non-stuttering package names** (`plan.Table`, not `plan.PlanTable`), and doc comments on every exported symbol.

### Tests

- Table-driven tests with `t.Run`; `t.Context()` for the context; `t.TempDir()` for SQLite.
- Benchmarks with `b.Loop()`.
- Golden files under `testdata/`, regenerated with `go test ./... -update`.
- Integration tests behind an `integration` build tag, so that `go test ./...` stays fast and Docker-free.
- `testing/synctest` to test the generator's concurrency (workers, reordering) without real waits.

Go 1.27's new features will be checked in the release notes when coding starts, and added here if they change any of these choices.

## Test strategy

| Level | What | How |
|---|---|---|
| Unit | parsing, expressions, sorting, counts, ids | standard Go tests, case tables |
| Determinism | same seed → same output | golden files: hash of the rows generated by `--dry-run` |
| Properties | no dangling reference, `per parent` counts within bounds | randomly generated fixtures |
| Integration | real loads, modes, JSON, scaffold round-trip | testcontainers (MySQL, PostgreSQL, SQL Server), temporary file (SQLite) |
| Performance | 1M rows per database | CI benchmark, outside PRs |

## Suggested implementation order

1. `fixture` + `expr` + `plan` + `gen`, with a "dry-run" writer: the whole deterministic core, testable without a database.
2. The SQLite dialect: first real load, no container.
3. PostgreSQL, then MySQL, then SQL Server.
4. The `--append` and `--truncate` modes (with confirmation).
5. `scaffold`.
6. Distribution: goreleaser, Docker image, README.
