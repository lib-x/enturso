# Enturso Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build a small ent driver adapter that lets generated ent clients use Turso's Go SQLite-compatible driver without registering over the global `sqlite3` driver name.

**Architecture:** `enturso` opens `database/sql` with Turso's registered driver name, then wraps the pool with ent's SQL driver using `dialect.SQLite`. Existing `*sql.DB` pools, including sync pools created by `tursogo`, are accepted through `OpenDB`.

**Tech Stack:** Go, `entgo.io/ent`, `turso.tech/database/tursogo`, `database/sql`.

## Global Constraints

- Do not register or replace the global `sqlite3` driver name.
- Public ent dialect must be `dialect.SQLite`.
- Keep the first implementation as a thin wrapper; no SQL rewrite or custom migration layer unless tests prove it is required.
- Tests verify behavior through public APIs.

---

### Task 1: Public Driver Wrapper

**Files:**
- Create: `go.mod`
- Create: `enturso.go`
- Create: `enturso_test.go`

**Interfaces:**
- Produces: `Open(dsn string, opts ...Option) (*entsql.Driver, error)`
- Produces: `OpenContext(ctx context.Context, dsn string, opts ...Option) (*entsql.Driver, error)`
- Produces: `OpenDB(db *sql.DB, opts ...Option) *entsql.Driver`
- Produces: `NewDriver(db *sql.DB, opts ...Option) *entsql.Driver`

- [ ] Write failing tests for dialect, SQL execution, transaction rollback, and pool options.
- [ ] Run `go test ./...` and confirm compile failure before implementation.
- [ ] Implement the wrapper using `sql.Open("turso", dsn)` and `entsql.OpenDB(dialect.SQLite, db)`.
- [ ] Run `go test ./...` and confirm tests pass.

### Task 2: Generated Ent Integration

**Files:**
- Modify: `enturso_test.go`

**Interfaces:**
- Consumes: `Open(dsn string, opts ...Option) (*entsql.Driver, error)`

- [ ] Write a test that generates an ent client fixture, uses `ent.NewClient(ent.Driver(drv))`, runs `Schema.Create`, and performs CRUD.
- [ ] Run the integration test and confirm failure if fixture wiring is incomplete.
- [ ] Add any minimal test helper code needed to generate the fixture.
- [ ] Run `go test ./...`.

### Task 3: Documentation

**Files:**
- Create: `README.md`

**Interfaces:**
- Consumes: public API from Task 1.

- [ ] Document local database usage with `enturso.Open`.
- [ ] Document sync usage with `tursogo.NewTursoSyncDb(...).Connect(ctx)` and `enturso.OpenDB`.
- [ ] Run `go test ./...` after docs are added.
