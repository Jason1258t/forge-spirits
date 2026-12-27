#!/bin/sh
# Invoked from backend by playwright.workspace.config.ts. No ambient DB access.
set -eu
dir=$(mktemp -d /tmp/forge-task-panel.XXXXXXXX)
cleanup() {
  if test -f "$dir/pg/postmaster.pid"; then
    pg_ctl -D "$dir/pg" -m immediate -w stop || return
  fi
  rm -rf "$dir"
}
trap cleanup EXIT
trap 'exit 1' INT TERM
driver=sqlite
unset FS_PANEL_DB
if test "${FS_TEST_INITDB:-}" = 1; then
  driver=postgres
  initdb -D "$dir/pg" -U admin --auth-local=trust --auth-host=reject -E UTF8 --no-locale --no-sync >/dev/null
  pg_ctl -D "$dir/pg" -w -t 10 -l "$dir/server.log" -o "-F -c listen_addresses='' -k $dir" start
  psql -X -v ON_ERROR_STOP=1 -h "$dir" -p 5432 -U admin -d postgres -f ../taskpg/schema.sql >/dev/null
  psql -X -v ON_ERROR_STOP=1 -h "$dir" -p 5432 -U admin -d postgres <<'SQL'
CREATE ROLE fs_panel LOGIN;
GRANT USAGE ON SCHEMA forge_tasks TO fs_panel;
GRANT EXECUTE ON FUNCTION forge_tasks.read(text,jsonb), forge_tasks.write(text,text,text,jsonb) TO fs_panel;
INSERT INTO forge_tasks.bindings(login,project,worker_id) VALUES ('fs_panel','site',NULL);
SQL
  export FS_PANEL_DB="host=$dir port=5432 dbname=postgres sslmode=disable user=fs_panel"
fi
go run -mod=readonly ./cmd/forge-backend-shared -local-user -tasks "$driver" -init-project site \
  -data-dir "$dir" -listen 127.0.0.1:18171 -origin http://127.0.0.1:5187
