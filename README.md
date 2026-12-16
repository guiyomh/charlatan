[![CI](https://github.com/guiyomh/charlatan/actions/workflows/ci.yaml/badge.svg)](https://github.com/guiyomh/charlatan/actions/workflows/ci.yaml)
[![Go Report Card](https://goreportcard.com/badge/github.com/guiyomh/charlatan)](https://goreportcard.com/report/github.com/guiyomh/charlatan)
[![codecov](https://codecov.io/gh/guiyomh/charlatan/branch/main/graph/badge.svg)](https://codecov.io/gh/guiyomh/charlatan)

# Charlatan

**Deterministic fixtures for SQL databases.** Describe your data in YAML, and
Charlatan fills MySQL, MariaDB, PostgreSQL, SQL Server or SQLite with it: the
same seed always gives the same rows, ids included, from ten rows to millions.

```yaml
customer:
  customer_{1..1000}:
    email: '{email}'
    first_name: '{firstname}'

order:
  order_{0..5 per customer}:        # 0 to 5 orders for each customer
    customer_id: '@parent'
    total: '{price:1,500}'
```

```console
$ charlatan load fixtures/ --dsn sqlite://shop.db
Loaded 3510 rows in 10ms (seed 42).

#  TABLE     ROWS  IDS
1  customer  1000  1..1000
2  order     2510  1..2510
```

- **Deterministic**: tests can assert on `customer 12`'s email, on every
  machine and in five years. Ids are assigned by Charlatan, not the database.
- **Fast**: rows are generated in a stream and sent in bulk (`COPY` for
  PostgreSQL, multi-row `INSERT` elsewhere), in a single transaction.
- **Any language**: one self-contained binary, for PHP, Node, Python, Go… test
  suites, Makefiles and CI.
- **Readable**: the [nelmio/alice](https://github.com/nelmio/alice) syntax,
  with [gofakeit](https://github.com/brianvoe/gofakeit) generators.

## Contents

- [Install](#install)
- [Quick start](#quick-start)
- [Writing fixtures](#writing-fixtures)
- [Loading](#loading)
- [Determinism](#determinism)
- [Using it from your tests](#using-it-from-your-tests)
- [Development](#development)

## Install

**Homebrew** (macOS, Linux):

```bash
brew install --cask guiyomh/tap/charlatan
```

**Binaries** for Linux, macOS and Windows (amd64, arm64) are attached to each
[release](https://github.com/guiyomh/charlatan/releases), with checksums.

**From source** (Go 1.27.5+ and [Task](https://taskfile.dev)):

```bash
git clone https://github.com/guiyomh/charlatan && cd charlatan
task build        # writes bin/charlatan
```

**Docker**: each release also publishes `ghcr.io/guiyomh/charlatan` (linux/amd64
and linux/arm64). Mount your fixtures in `/work`:

```bash
docker run --rm -v "$PWD:/work" ghcr.io/guiyomh/charlatan:latest \
  load fixtures/ --dsn postgres://app:secret@host.docker.internal:5432/shop
```

Inside the container, `localhost` is the container itself: reach a database on
your machine with `host.docker.internal` (or `--network host` on Linux), or by
its service name in Docker Compose.

## Quick start

1. **Scaffold** fixtures from an existing schema. Charlatan reads the tables,
   orders them by foreign keys and guesses a generator for each column:

   ```bash
   charlatan scaffold --dsn mysql://root:secret@localhost:3306/shop -o fixtures/shop.yaml
   ```

2. **Review** the guesses in `fixtures/shop.yaml`, then **preview** what would
   be inserted, without touching the database:

   ```bash
   charlatan load fixtures/ --dry-run
   ```

   ```console
   Dry run (seed 42): nothing was written.

   #  TABLE     ROWS
   1  customer  21
   2  seller    2
   3  order     50
      total     73

   customer (first 1 rows)
     customer_william  {"email":"freedom@example.org","first_name":"William","id":1,"last_name":"Wallace","vip":true}
   …
   Digest: sha256:68490f17935eed00b6d4609c8760b8c08865d2206558ab5bc92ecebee73155de
   ```

3. **Load**:

   ```bash
   charlatan load fixtures/ --dsn mysql://root:secret@localhost:3306/shop
   ```

## Writing fixtures

A fixture file maps tables to rows. Each row has a name, used to reference it;
the primary key is assigned by Charlatan (`1, 2, 3…` in declaration order) and
is not written in the YAML.

```yaml
customer:
  customer_tpl (template):          # not inserted: a base for other rows
    first_name: '{firstname}'
    last_name: '{lastname}'
  customer_william:                 # a single, named row
    first_name: William
    last_name: Wallace
    email: freedom@example.org
    vip: true
  customer_{1..20} (extends customer_tpl):
    email: '{email}'
    vip: false

seller:
  seller_{alice,bob}:               # one row per value
    name: '{current}'               # alice, then bob
    manager_id: '@customer_william'

order:
  order_{0..5 per customer}:
    customer_id: '@parent'
    seller_id: '@seller_*'
    reference: 'ORD-{current}'
    total: '{price:1,500}'
    created_at: '{date}'
```

| Syntax | Meaning |
|---|---|
| `name_{1..N}` | N rows, `name_1` to `name_N` |
| `name_{a,b,c}` | one row per value |
| `{current}` | the current value of the series (`1`, `2`… or `a`, `b`…) |
| `(template)`, `(extends tpl)` | field inheritance; templates are not inserted |
| `'{generator}'`, `'{generator:arg1,arg2}'` | a [gofakeit generator](https://github.com/brianvoe/gofakeit#functions): `{email}`, `{number:1,100}`, `{randomstring:[fr,en,es]}`… |
| `'ORD-{current}-{word}'` | text mixed with generators |
| `name (generator):` + `'{name}'` | your own generator: a list of values drawn at random, by weight or in turn (see [below](#custom-generators)) |
| `'@customer_william'` | the id of that row |
| `'@customer_*'` | the id of a `customer_…` row picked at random (deterministically) |
| `name_{0..5 per customer}` + `'@parent'` | 0 to 5 rows for each `customer`, pointing at it |

A table can be spread over several files; directories are read recursively.
Tables are inserted in dependency order, whatever the order in the files, and a
reference cycle is reported with its path.

**JSON columns** are written as nested YAML. Generators and references work at
any level, and types are kept (`{bool}` gives `true`, not `"true"`):

```yaml
customer:
  customer_{1..20}:
    preferences:
      newsletter: '{bool}'
      language: '{randomstring:[fr,en,es]}'
      theme: dark
    tags:
      '{1..3}x': '{word}'           # a list of 1 to 3 words
```

### Custom generators

When gofakeit has nothing for your domain (ticket classes, product codes,
festivals…), declare your own generator at the top level of any fixture file,
with `(generator)` after its name, then call it like any other: `'{name}'`.

```yaml
ticket_class (generator):
  weighted:                 # drawn proportionally to the weights
    economy: 70
    business: 25
    first: 5

festival (generator):
  pick: [Hellfest, Vieilles Charrues, Francofolies]   # drawn uniformly

gate (generator):
  cycle: [A, B, C]          # A, B, C, A, B, C… following the rows

ticket:
  ticket_{1..500}:
    class: '{ticket_class}'
    event: '{festival}'
    seat: '{gate}{number:1,40}'
```

| Strategy | Written as | Draws |
|---|---|---|
| `pick` | a list of values | one value at random, each with the same chance |
| `weighted` | a map `value: weight` | one value at random, with a chance proportional to its weight (integers; `0` never comes out) |
| `cycle` | a list of values | the values in turn: the nth row of the table gets the nth value, and starts over at the end |

- **Values are fixture values**: they can mix text, gofakeit generators,
  references and other custom generators (`'{gate}-{number:1,9}'`,
  `'@customer_*'`). A generator that calls itself, even through another one,
  is an error.
- **Types are kept**: `pick: [1, 2, 3]` gives numbers, `'{name}'` alone keeps
  the type of the value drawn.
- **Deterministic**, like everything else: the draw uses the seed of the cell,
  so the same seed gives the same values. A `cycle` follows the row's position
  in its table, so with `--append` it continues after the existing rows.
- A generator is known in every file of the load, whatever the file it is
  declared in. Its name uses letters, digits and underscores, cannot be the
  name of a gofakeit generator, and takes no arguments.

Errors point at the file, line and column:

```console
charlatan: error: fixtures/orders.yaml:7:13: unknown generator {pirce}
```

The full syntax is described in the [specification](doc/spec.md).

## Loading

```bash
charlatan load <files or directories…> --dsn <url> [flags]
```

| Database | DSN |
|---|---|
| PostgreSQL | `postgres://user:password@host:5432/db?sslmode=disable` |
| MySQL, MariaDB | `mysql://user:password@host:3306/db` |
| SQL Server | `sqlserver://user:password@host:1433?database=db` |
| SQLite | `sqlite://path/to/file.db` |

The DSN can also come from `CHARLATAN_DSN`. Before writing anything, Charlatan
checks the fixtures against the schema (unknown tables or columns, missing
single-column primary key) and reports every problem at once.

### Tables that already contain rows

Since Charlatan assigns ids itself, it refuses by default to load into
non-empty tables:

```console
charlatan: error: target tables are not empty: customer (21 rows), seller (2 rows), order (50 rows); charlatan assigns ids itself: use --append to add rows after the existing ones, or --truncate to empty the tables first
```

| Flag | Behavior |
|---|---|
| *(none)* | refuses non-empty tables |
| `--append` | numbers new rows after `MAX(id)` of each table; references only target rows of this load |
| `--truncate` | empties the target tables, then loads, in one transaction, and resets identity counters |

`--truncate` shows the database and the tables it will empty, then asks you to
type the database name. Without a terminal (CI, scripts) it needs `--yes`:

```bash
charlatan load fixtures/ --dsn "$DATABASE_URL" --truncate --yes
```

After a load, the database's own counters (sequences, `AUTO_INCREMENT`,
`IDENTITY`) continue after the loaded ids, so your application can insert rows
right away.

### Other flags

| Flag | Default | |
|---|---|---|
| `--seed` | `42` | seed of the generated data |
| `--now` | `2026-01-01` | reference date of date generators (see below) |
| `--dry-run` | | generate everything and print a summary, without a database |
| `--sample` | `3` | rows shown per table with `--dry-run` |
| `--batch-size` | `1000` | rows sent per insert |

## Determinism

Same Charlatan version + same fixtures + same `--seed` + same `--now` = same
data, ids included.

- Each value is seeded by its table, column and row position: adding a table
  or a column does not change the others.
- `--dry-run` prints a **digest** of all generated rows. Equal digests mean
  identical data, which makes a handy CI check.
- **No clock**: gofakeit's `{date}`, `{year}`, `{pastdate}`, `{futuredate}`
  and `{daterange}` normally depend on today's date. Charlatan computes them
  from `--now` instead, which never moves on its own. The few generators that
  read the clock where this cannot be done (`{creditcard}`, `{car}`,
  `{person}`, `{useragent}`…) are refused with an alternative.
- gofakeit is pinned: a new version may change generated values, so it is
  only upgraded on purpose, and the changelog says when data changes.

## Using it from your tests

Load a known dataset before your test suite, then assert on it.

**PHP (PHPUnit bootstrap)**

```php
// tests/bootstrap.php
passthru('charlatan load tests/fixtures --dsn "$DATABASE_URL" --truncate --yes', $code);
if ($code !== 0) {
    exit($code);
}
```

**Makefile**

```makefile
fixtures:
	charlatan load fixtures/ --dsn "$(DATABASE_URL)" --truncate --yes
```

**GitHub Actions**

```yaml
- name: Load fixtures
  run: charlatan load fixtures/ --dsn "postgres://postgres:postgres@localhost:5432/app?sslmode=disable" --truncate --yes
```

`charlatan` exits with `0` on success and `1` on any error, with the message on
standard error.

## Development

The project uses [Task](https://taskfile.dev); tools are pinned in
`tools/go.mod`.

| Command | |
|---|---|
| `task build` | build `bin/charlatan` |
| `task test` | unit tests, with coverage |
| `task test:integration` | all tests, against real PostgreSQL, MySQL and SQL Server (needs Docker), with coverage; this is what CI sends to Codecov |
| `task lint` | golangci-lint, including the architecture rules |
| `task ci` | what CI runs: tidy check, lint, tests, govulncheck |

The design is described in [doc/architecture.md](doc/architecture.md).

## License

[AGPL-3.0](LICENSE)
