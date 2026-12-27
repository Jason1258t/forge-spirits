#!/bin/sh
# Invoked from backend by playwright.workspace.config.ts. No ambient DB access.
set -eu
umask 077
dir=$(mktemp -d /tmp/forge-task-panel.XXXXXXXX)
cleanup() {
  for pid in "${daemon:-}" "${panel:-}"; do
    if test -n "$pid"; then kill "$pid" 2>/dev/null || true; wait "$pid" || true; fi
  done
  if test -f "$dir/pg/postmaster.pid"; then
    pg_ctl -D "$dir/pg" -m immediate -w stop || return
  fi
  rm -rf "$dir"
}
trap cleanup EXIT
trap 'exit 1' INT TERM
driver=sqlite
unset FS_PANEL_DB FS_WORKER_DB FS_PROJECTS_DIR FS_REPOSITORY_POLICY
../integration/pki.sh "$dir"
tasks="driver: sqlite, path: tasks.db"
if test "${FS_TEST_INITDB:-}" = 1; then
  driver=postgres
  initdb -D "$dir/pg" -U admin --auth-local=trust --auth-host=reject -E UTF8 --no-locale --no-sync >/dev/null
  pg_ctl -D "$dir/pg" -w -t 10 -l "$dir/server.log" -o "-F -c listen_addresses='' -k $dir" start
  psql -X -v ON_ERROR_STOP=1 -h "$dir" -p 5432 -U admin -d postgres -f ../taskpg/schema.sql >/dev/null
  psql -X -v ON_ERROR_STOP=1 -h "$dir" -p 5432 -U admin -d postgres <<'SQL'
CREATE ROLE fs_panel LOGIN;
CREATE ROLE fs_worker LOGIN;
GRANT USAGE ON SCHEMA forge_tasks TO fs_panel,fs_worker;
GRANT EXECUTE ON FUNCTION forge_tasks.read(text,jsonb), forge_tasks.write(text,text,text,jsonb) TO fs_panel,fs_worker;
INSERT INTO forge_tasks.bindings(login,project,worker_id) VALUES ('fs_panel','site',NULL),('fs_worker','site','home');
SQL
  tasks="driver: postgres, dsnRef: env:FS_WORKER_DB"
  export FS_WORKER_DB="host=$dir port=5432 dbname=postgres sslmode=disable user=fs_worker"
  export FS_PANEL_DB="host=$dir port=5432 dbname=postgres sslmode=disable user=fs_panel"
fi
cat > "$dir/worker.yaml" <<YAML
apiVersion: forge.spirits/v1
worker: {id: home, dataDir: ./data, maxContractors: 1, initiallyPaused: true}
tasks: {$tasks}
history: {driver: sqlite, path: history.db}
artifacts: {driver: local, directory: artifacts}
modules: []
backend:
  grpc: 127.0.0.1:18172
  events: wss://127.0.0.1:18173/internal/worker/v1/events
  caFile: ./ca.pem
  certFile: ./worker.pem
  keyRef: file:$dir/worker.key
YAML
go build -mod=readonly -o "$dir/panel" ./cmd/forge-backend-shared
(cd ../worker && go build -mod=readonly -o "$dir/worker" ./cmd/forge-spirits)
"$dir/panel" -local-user -static-dir ../frontend/dist -tasks "$driver" -init-project site \
  -data-dir "$dir/data" -listen 127.0.0.1:5187 -origin http://127.0.0.1:5187 \
  -worker home -grpc 127.0.0.1:18172 -events 127.0.0.1:18173 -ca "$dir/ca.pem" \
  -cert "$dir/server.pem" -key "$dir/server.key" -client-cert "$dir/worker.pem" &
panel=$!
until curl -fsS --noproxy '*' http://127.0.0.1:5187/api/v1/projects >/dev/null 2>&1; do
  kill -0 "$panel" || exit 1
  sleep 0.1
done
FS_CONFIG="$dir/worker.yaml" "$dir/worker" serve &
daemon=$!
wait "$daemon"
