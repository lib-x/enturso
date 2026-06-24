package enturso_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lib-x/enturso"

	"entgo.io/ent/dialect"
)

func TestOpenUsesSQLiteDialectAndExecutesSQL(t *testing.T) {
	ctx := context.Background()
	drv, err := enturso.Open(":memory:")
	if err != nil {
		t.Fatalf("Open(:memory:) error = %v", err)
	}
	defer drv.Close()

	if got, want := drv.Dialect(), dialect.SQLite; got != want {
		t.Fatalf("Dialect() = %q, want %q", got, want)
	}

	db := drv.DB()
	if _, err := db.ExecContext(ctx, `CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT NOT NULL)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO users (name) VALUES (?)`, "Alice"); err != nil {
		t.Fatalf("insert row: %v", err)
	}
	var name string
	if err := db.QueryRowContext(ctx, `SELECT name FROM users WHERE id = ?`, 1).Scan(&name); err != nil {
		t.Fatalf("query row: %v", err)
	}
	if name != "Alice" {
		t.Fatalf("queried name = %q, want Alice", name)
	}
}

func TestOpenMemoryUsesSingleConnection(t *testing.T) {
	drv, err := enturso.Open(":memory:")
	if err != nil {
		t.Fatalf("Open(:memory:) error = %v", err)
	}
	defer drv.Close()

	if got, want := drv.DB().Stats().MaxOpenConnections, 1; got != want {
		t.Fatalf("MaxOpenConnections = %d, want %d", got, want)
	}
}

func TestOpenAppliesPoolOptionsForFileDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	drv, err := enturso.Open(path, enturso.WithMaxOpenConns(3), enturso.WithMaxIdleConns(2))
	if err != nil {
		t.Fatalf("Open(%q) error = %v", path, err)
	}
	defer drv.Close()

	if got, want := drv.DB().Stats().MaxOpenConnections, 3; got != want {
		t.Fatalf("MaxOpenConnections = %d, want %d", got, want)
	}
}

func TestOpenDBWrapsExistingTursoPool(t *testing.T) {
	db, err := sql.Open(enturso.DriverName, ":memory:")
	if err != nil {
		t.Fatalf("sql.Open error = %v", err)
	}

	drv := enturso.OpenDB(db, enturso.WithMaxOpenConns(1))
	defer drv.Close()

	if drv.DB() != db {
		t.Fatal("OpenDB did not preserve the provided *sql.DB")
	}
	if got, want := drv.Dialect(), dialect.SQLite; got != want {
		t.Fatalf("Dialect() = %q, want %q", got, want)
	}
}

func TestTxRollback(t *testing.T) {
	ctx := context.Background()
	drv, err := enturso.Open(":memory:")
	if err != nil {
		t.Fatalf("Open(:memory:) error = %v", err)
	}
	defer drv.Close()

	if _, err := drv.DB().ExecContext(ctx, `CREATE TABLE rollback_test (id INTEGER)`); err != nil {
		t.Fatalf("create table: %v", err)
	}

	tx, err := drv.Tx(ctx)
	if err != nil {
		t.Fatalf("Tx: %v", err)
	}
	if err := tx.Exec(ctx, `INSERT INTO rollback_test (id) VALUES (?)`, []any{1}, nil); err != nil {
		_ = tx.Rollback()
		t.Fatalf("tx insert: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("Rollback: %v", err)
	}

	var count int
	if err := drv.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM rollback_test`).Scan(&count); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if count != 0 {
		t.Fatalf("row count after rollback = %d, want 0", count)
	}
}

func TestGeneratedEntClientUsesEntursoDriver(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), fmt.Sprintf(`module entursofixture

go 1.24.0

require (
	entgo.io/ent v0.14.6
	github.com/lib-x/enturso v0.0.0
)

replace github.com/lib-x/enturso => %s
`, moduleRoot(t)))
	writeFile(t, filepath.Join(dir, "ent", "schema", "user.go"), `package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

type User struct{ ent.Schema }

func (User) Fields() []ent.Field {
	return []ent.Field{
		field.String("name").Unique(),
		field.JSON("meta", map[string]any{}).Optional(),
	}
}

func (User) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("pets", Pet.Type),
	}
}
`)
	writeFile(t, filepath.Join(dir, "ent", "schema", "pet.go"), `package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

type Pet struct{ ent.Schema }

func (Pet) Fields() []ent.Field {
	return []ent.Field{
		field.String("name"),
	}
}

func (Pet) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("owner", User.Type).Ref("pets").Unique().Required(),
	}
}
`)
	run(t, dir, "go", "mod", "tidy")
	run(t, dir, "go", "get", "entgo.io/ent/cmd/ent@v0.14.6")
	run(t, dir, "go", "run", "entgo.io/ent/cmd/ent", "generate", "./ent/schema")
	writeFile(t, filepath.Join(dir, "enturso_integration_test.go"), `package entursofixture

import (
	"context"
	"testing"

	"github.com/lib-x/enturso"
	entursomigrate "github.com/lib-x/enturso/migrate"

	"entursofixture/ent"
	entmigrate "entursofixture/ent/migrate"
	"entursofixture/ent/user"
)

func TestEntClientCRUD(t *testing.T) {
	ctx := context.Background()
	drv, err := enturso.Open(":memory:")
	if err != nil {
		t.Fatalf("enturso.Open: %v", err)
	}
	defer drv.Close()

	client := ent.NewClient(ent.Driver(drv))
	defer client.Close()

	if err := entursomigrate.NewSchema(drv, entmigrate.Tables).Create(ctx); err != nil {
		t.Fatalf("schema create: %v", err)
	}

	alice, err := client.User.Create().
		SetName("Alice").
		SetMeta(map[string]any{"tier": "gold"}).
		Save(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	if _, err := client.Pet.Create().SetName("Turso").SetOwner(alice).Save(ctx); err != nil {
		t.Fatalf("create pet: %v", err)
	}

	got, err := client.User.Query().Where(user.Name("Alice")).Only(ctx)
	if err != nil {
		t.Fatalf("query user: %v", err)
	}
	if got.ID != alice.ID || got.Name != "Alice" {
		t.Fatalf("queried user = %#v, want id %d name Alice", got, alice.ID)
	}

	pets, err := got.QueryPets().All(ctx)
	if err != nil {
		t.Fatalf("query pets: %v", err)
	}
	if len(pets) != 1 || pets[0].Name != "Turso" {
		t.Fatalf("pets = %#v, want one Turso pet", pets)
	}
}
`)
	run(t, dir, "go", "mod", "tidy")
	run(t, dir, "go", "test", "./...")
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func run(t *testing.T, dir, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s failed: %v\n%s", name, strings.Join(args, " "), err, out)
	}
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return wd
}
