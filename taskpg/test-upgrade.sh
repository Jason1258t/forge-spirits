#!/usr/bin/env bash
# Compare the real v1.0.0 adapters, the new adapters and a restored backup.
# All paths and connections are generated here. No configured database is used.
set -euo pipefail
cd "$(dirname "$0")/.."
project=$PWD
export GOMAXPROCS=2 GOPROXY=off GOWORK=off
scratch=$(mktemp -d /tmp/forge-upgrade.XXXXXX)
disposable_postgres() { env -i PATH="$PATH" LC_ALL=C PGHOST="$scratch" PGUSER=admin PGDATABASE=postgres "$@"; }
cleanup() {
  if [[ -f "$scratch/pg/postmaster.pid" ]]; then
    disposable_postgres pg_ctl -D "$scratch/pg" -m fast -w stop >/dev/null || return 1
  fi
  rm -rf -- "$scratch"
}
trap cleanup EXIT
mkdir "$scratch/v1"
git archive v1.0.0 | tar -xf - -C "$scratch/v1"
disposable_postgres initdb -D "$scratch/pg" -U admin --auth-local=trust --auth-host=reject -E UTF8 --no-locale --no-sync >/dev/null
disposable_postgres pg_ctl -D "$scratch/pg" -l "$scratch/pg.log" -o "-h '' -k $scratch" -w start >/dev/null
cat > "$scratch/fixture.go" <<'GO'
package main

import (
	"context"
	"encoding/json"
	"fmt"
	t "forge.local/contracts/taskservice/v1"
	"forge.local/taskpg"
	"forge.local/worker/tasksqlite"
	"os"
)

type service interface {
	t.TaskService
	RegisterProject(context.Context, t.Write, string, string) (t.Project, error)
}

var ctx = context.Background()

func check(err error) {
	if err != nil {
		panic(err)
	}
}
func op(key string) t.Write { return t.Write{ActorID: "owner", IdempotencyKey: key} }
func fixture(s service, stage string) {
	if stage == "seed" {
		_, err := s.RegisterProject(ctx, op("register"), "site", "")
		check(err)
		a, err := s.Create(ctx, op("a"), "site", t.Fields{Title: "A"})
		check(err)
		b, err := s.Create(ctx, op("b"), "site", t.Fields{Title: "B", DependsOn: []string{a.TaskID}})
		check(err)
		_, err = s.Enqueue(ctx, op("queue"), b.Key, b.Revision)
		check(err)
	}
	id, err := s.AuthorityID(ctx)
	check(err)
	v, err := s.List(ctx, "site", t.Page{})
	check(err)
	if len(v.Items) != 2 {
		panic("missing tasks")
	}
	data, err := json.Marshal(v)
	check(err)
	fmt.Println(id, string(data))
	if stage == "upgrade" {
		extend(s, v.Items[0])
	}
}
func main() {
	root, stage, db := os.Args[1], os.Args[2], os.Args[3]
	dsn := "host=" + root + " port=5432 dbname=" + db + " sslmode=disable user=admin"
	if stage != "rollback" {
		check(taskpg.Migrate(ctx, dsn))
	}
	p, err := taskpg.Open(ctx, dsn)
	check(err)
	defer p.Close()
	local, err := tasksqlite.Open(root + "/" + db + ".sqlite")
	check(err)
	defer local.Close()
	fixture(p, stage)
	fixture(local, stage)
}
GO
cat > "$scratch/legacy.go" <<'GO'
package main

import t "forge.local/contracts/taskservice/v1"

func extend(service, t.Task) {}
GO
cat > "$scratch/current.go" <<'GO'
package main

import t "forge.local/contracts/taskservice/v1"

func extend(s service, v t.Task) {
	_, err := s.(t.WorkspaceEditor).Amend(ctx, op("edit"), v.Key, v.Revision, t.Edit{Note: &t.Note{Kind: "note", Text: "after migration"}})
	check(err)
	result, err := s.Get(ctx, v.Key)
	check(err)
	if result.Workspace == nil || result.Workspace.Version != 1 || result.Revision != v.Revision {
		panic("lost workspace")
	}
}
GO
run_task_fixture() {
  (cd "$1/worker" && go run -mod=readonly "$scratch/fixture.go" "$scratch/$2.go" "$scratch" "$3" "$4")
}
run_task_fixture "$scratch/v1" legacy seed postgres > "$scratch/before"
disposable_postgres pg_dump -Fc -f "$scratch/tasks.dump" postgres
sqlite3 "$scratch/postgres.sqlite" ".backup '$scratch/restored.sqlite'"
run_task_fixture "$project" current upgrade postgres > "$scratch/after"
cmp "$scratch/before" "$scratch/after"
disposable_postgres createdb restored
disposable_postgres pg_restore --exit-on-error -d restored "$scratch/tasks.dump"
run_task_fixture "$scratch/v1" legacy rollback restored > "$scratch/rollback"
cmp "$scratch/before" "$scratch/rollback"
echo "SQLite and PostgreSQL: v1.0.0 upgrade, workspace write and backup restore passed"
