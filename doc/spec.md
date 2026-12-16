# Charlatan — Specification

## Goals

1. **Deterministic data**: the same seed (`--seed`) and the same YAML files produce exactly the same data, ids included, on every run. Tests can therefore make reliable assertions.
2. **High volume**: load anything from a few rows to millions (pagination tests, performance tests), using bulk inserts.
3. **Language-agnostic**: a CLI shipped as a single binary (goreleaser) and a Docker image, usable from PHP, Node, Go… in a test script, a Makefile or CI.

## Supported databases

- MySQL / MariaDB
- PostgreSQL
- SQL Server (Microsoft)
- SQLite (pure-Go driver, no CGO: the binary stays self-contained)

Each database has a **dialect** that handles:

| | MySQL | PostgreSQL | SQL Server | SQLite |
|---|---|---|---|---|
| Identifier quoting | `` `col` `` | `"col"` | `[col]` | `"col"` |
| Bulk insert | multi-row `INSERT`, under 65,535 placeholders and half of `max_allowed_packet` | `COPY … FROM STDIN (FORMAT csv)`: PostgreSQL parses every value (enums, uuid, jsonb…) | multi-row `INSERT`, under 1,000 rows and 2,100 parameters (bulk copy cannot keep explicit identity values) | multi-row `INSERT`, under 32,000 parameters |
| Tool-assigned ids | direct; InnoDB moves `AUTO_INCREMENT` past them | direct, then sequences reset (`setval`) | `SET IDENTITY_INSERT ON`, table by table | direct |
| Constraints during load | enforced: tables are inserted in topological order | same | same | same (`foreign_keys` on) |
| Schema read from | `information_schema` | `pg_catalog` | `sys.*` views | `PRAGMA table_info` / `foreign_key_list` |

Everything runs in one transaction: any error rolls the whole load back.

## Design principles

- **Ids are computed by the tool.** Primary keys are assigned by Charlatan (1, 2, 3…, in declaration order) instead of being read back after each insert. References are therefore resolved before touching the database, which enables bulk inserts and guarantees determinism.
- **Reproducible generation.** A pseudo-random generator is derived from the global seed and the row identity (table + index). Adding a table does not change the data of the others.
- **Topological sort of tables** based on references, with cycle detection (clear error).
- **Determinism scope.** The guarantee holds for a given Charlatan version: same version + same seed + same fixtures = same data. Values come from gofakeit, so a new gofakeit version can change them. gofakeit is therefore pinned and never upgraded automatically (excluded from Dependabot); a weekly job opens an issue when a new version is out, the upgrade is done on purpose with `task gofakeit:upgrade`, and the changelog says when generated data changes.
- **No clock.** Some gofakeit generators read the current date (`{date}` and `{year}` draw a year up to the current one, `{pastdate}`/`{futuredate}` move with the hour, `{daterange}` ends today by default), so their data would change over time. Charlatan computes them from a fixed reference date instead (`--now`, 2026-01-01 by default): same seed, same data, today or in five years. Generators that read the clock where Charlatan cannot replace it (`{creditcard}`, `{creditcardexp}`, `{car}`, `{person}`, `{useragent}`, `{firefoxuseragent}`) are refused, with a suggestion.
- **Streaming.** Rows are generated and sent in batches (1,000 by default), without keeping everything in memory.

## YAML format

Fixtures use an alice-style syntax:

```yaml
customer:
  customer_tpl (template):
    first_name: '{firstname}'
    last_name: '{lastname}'
  customer_{1..10000} (extends customer_tpl):
    email: '{email}'

order:
  order_{1..50000}:
    customer_id: '@customer_*'     # a randomly picked customer (deterministic)
    total: '{price:1,500}'
    created_at: '{date}'
```

- `(template)` / `(extends tpl)`: field inheritance.
- `{1..N}` and `{a,b,c}`: series; `{current}` yields the value of the current iteration.
- `{function:args}`: gofakeit generators.
- `name (generator):` at the top level: a custom generator, called as `{name}` (see below).
- `@record_id`: reference to a specific row (replaced by its id).
- `@prefix_*`: reference to a `prefix_…` row **picked at random, deterministically** thanks to the seed.
- `{min..max per table}`: per-parent cardinality (see below); `@parent` yields the id of the current parent row.
- Files are read separately and then merged, not concatenated as raw text: a table can be spread across several files.

### Per-parent cardinality

To control the number of children per parent row, declare the rule in the child table's block:

```yaml
customer:
  customer_{1..10000}:
    email: '{email}'

order:
  order_{0..5 per customer}:      # 0 to 5 orders for each customer
    customer_id: '@parent'        # id of the current customer
    total: '{price:1,500}'
    created_at: '{date}'
```

How it works:

1. Charlatan walks through the `customer` rows in declaration order.
2. For each customer, a generator derived from the seed and the customer's identity draws a number between `min` and `max`.
3. It generates that many rows from the block, replacing `@parent` with the customer's id.
4. Generated rows are numbered sequentially (`order_1`, `order_2`…), and `{current}` holds that number.

The total number of rows therefore depends on the draw, and the same seed always gives the same distribution. The block accepts `(extends tpl)`. The parent must be a table declared in the fixtures; the dependency is taken into account by the topological sort.

The two ways to link tables:

| Syntax | What you set | Result |
|---|---|---|
| `@customer_*` | the total number of orders | each order points to a random customer |
| `{0..5 per customer}` + `@parent` | the bounds per customer | the total follows from the draw |

### JSON columns

A JSON column is written as a nested YAML object or list. Generators and references work at any level:

```yaml
customer:
  customer_{1..1000}:
    email: '{email}'
    preferences:                 # JSON / JSONB column
      newsletter: '{bool}'
      language: '{randomstring:[fr,en,es]}'
      theme: dark                # fixed value
    addresses:                   # fixed list of 2 items
      - street: '{street}'
        city: '{city}'
        zip: '{zip}'
      - street: '{street}'
        city: '{city}'
        zip: '{zip}'
    tags:                        # variable-size list: 1 to 3 items
      '{1..3}x': '{word}'
```

Result for `preferences`: `{"newsletter": true, "language": "fr", "theme": "dark"}`.

Rules:

- **A nested value (object or list) is serialized to JSON** at insert time. A scalar value is never implicitly converted to JSON.
- **Types are preserved.** A generator that returns a boolean or a number (`{bool}`, `{number:1,10}`) yields a JSON boolean or number, not a string. Fixed values follow YAML typing (`true`, `42`, `"42"`).
- **A variable-size list** is written `'{min..max}x': <item>`. Its size is drawn using the seed, and the item can be a scalar or an object.
- **`@ref` inside JSON** is replaced by the id of the referenced row, with the same dependency for the topological sort.

How it is sent to each database:

| Database | Column type | Sent as |
|---|---|---|
| PostgreSQL | `json` / `jsonb` | JSON string, cast with `::jsonb` if needed |
| MySQL | `JSON` | JSON string |
| SQL Server | `NVARCHAR(MAX)` (or `json` on recent versions) | JSON string |
| SQLite | `TEXT` (`json_*` functions) | JSON string |


### Custom generators

A top-level key followed by `(generator)` declares a generator instead of a table. Its value is a map with exactly one strategy:

```yaml
ticket_class (generator):
  weighted:
    economy: 70
    business: 25
    first: 5

festival (generator):
  pick: [Hellfest, Vieilles Charrues, Francofolies]

gate (generator):
  cycle: [A, B, C]

ticket:
  ticket_{1..500}:
    class: '{ticket_class}'
    event: '{festival}'
    seat: '{gate}{number:1,40}'
```

| Strategy | Value | Result |
|---|---|---|
| `pick` | a non-empty list | a value drawn uniformly |
| `weighted` | a non-empty map `value: weight` | a value drawn with a probability proportional to its weight; weights are non-negative integers with a positive sum |
| `cycle` | a non-empty list | the value at `index mod length`, where `index` is the row's position in its table (0-based, `--append` offset included) |

Rules:

- **Values are compiled like field values.** They can contain text, gofakeit generators, references (which count for the topological sort) and other custom generators. Cycles between generators are rejected at load time, with their path (`a → b → a`).
- **Types are preserved**, as for fixed values: `pick: [1, 2]` yields integers, and a value made of a single placeholder keeps the type of what it draws. Map keys of `weighted` keep their YAML type too.
- **Determinism.** `pick` and `weighted` draw with the cell's random generator (seed, table, column, row), so they inherit the guarantees above. `cycle` draws nothing.
- **Scope and names.** Generators are shared by all the files of a load, whatever the file they are declared in; declaring one twice is an error. Names match `[A-Za-z_][A-Za-z0-9_]*`, cannot be `current` nor a gofakeit generator name, and take no arguments (`{name:1}` is an error).

## Commands

```
charlatan load <paths...> --dsn <dsn> [--seed N] [--now DATE] [--batch-size N] [--truncate [--yes] | --append] [--dry-run]
charlatan scaffold --dsn <dsn> [--tables a,b] [--rows N] [-o fixtures.yaml [--force]]
```

- `--dsn`: `mysql://…`, `postgres://…`, `sqlserver://…` or `sqlite://path.db`; the dialect is inferred from the URL scheme.
- `--seed`: seed (fixed default value, so runs are deterministic without specifying anything).
- `--now`: reference date of date generators (`YYYY-MM-DD` or RFC 3339, 2026-01-01 by default). Set it to get dates around another day; it never follows the clock.
- `--dry-run`: prints the SQL or statistics without writing anything.

### Load modes

Since ids are assigned by Charlatan, loading into a table that already contains rows would cause key conflicts. Three behaviors:

| Mode | Behavior |
|---|---|
| default | checks that the target tables are empty; otherwise, fails with an error listing the non-empty tables and suggesting `--append` or `--truncate` |
| `--append` | reads `MAX(id)` of each table at startup and numbers new rows after it. Values are seeded by each row's position in its table, so appended rows get new values (generated unique columns stay unique) and data stays deterministic for the same initial state. `@x` references only target rows generated by this load |
| `--truncate` | empties the target tables before loading, then resets identity counters |

`--append` and `--truncate` are mutually exclusive.

**Confirmation for `--truncate`.** Before emptying anything, Charlatan shows the target database (host and name, without the password), the list of tables and their row counts, then asks the user to type the database name to confirm. Without an interactive terminal (CI, script), `--yes` is required; otherwise the command fails without emptying anything. Tables are emptied in reverse dependency order, in the same transaction as the load when the database allows it. When the target tables are already empty, there is nothing to confirm.

How each database empties tables and resets identity counters:

| Database | Emptying | Identity counters |
|---|---|---|
| PostgreSQL | `TRUNCATE … RESTART IDENTITY`, in the transaction; refused when a non-target table references a target table (no `CASCADE`) | restarted, then moved past the loaded ids |
| MySQL / MariaDB | `DELETE` (`TRUNCATE` would commit and refuses referenced tables) | `AUTO_INCREMENT` reset after the commit, since it is DDL |
| SQL Server | `DELETE` (`TRUNCATE` refuses referenced tables) | `DBCC CHECKIDENT … RESEED`, in the transaction |
| SQLite | `DELETE` | `AUTOINCREMENT` counters removed from `sqlite_sequence` |

### `scaffold`

Reads the database schema (`information_schema`, or `PRAGMA table_info` / `foreign_key_list` for SQLite) and generates a starter YAML:

- one entry per table, ordered by dependencies;
- a generator guessed for each column, based on its name (`email`, `first_name`, `phone`, `*_at`…) then its type (`VARCHAR(n)`, `INT`, `DECIMAL`, `DATETIME`, `BOOL`…);
- foreign keys turned into `@table_*`;
- JSON columns initialized with an empty `{}` object to fill in;
- auto-increment columns and columns with a default value skipped;
- dates generated between fixed bounds (`{daterange:…}`), in a recent range a column of dates usually expects;
- what cannot be guessed left as a comment: self references, composite foreign keys, references to tables outside `--tables`, tables without a single-column primary key, unknown types (a `TODO` when the column is required).

The output loads as is (`--rows` rows per table, 10 by default): it is a starting point to review, not a finished fixture.

## Out of scope (for now)

- A public Go library (the code stays in `internal/`).
- Same-rank references (`@customer_{current}`), beyond what `{current}` already provides.
- Oracle (driver depends on Oracle client libraries, specific identity handling).

## Tests

- Unit tests: parsing, series, templates, topological sort, determinism (same seed → same bytes).
- Integration tests on MySQL, PostgreSQL and SQL Server via testcontainers; SQLite on a temporary file.
