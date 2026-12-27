"""Plan enrichment against saved import receipts or a loopback panel replica.

Default is read-only. No create, queue, close, remote TFC or database access.
"""
import argparse
import hashlib
import http.client
import json
from pathlib import Path
import re
from collections import Counter


def read(path):
    return json.loads(path.read_text(encoding="utf-8"))


def api(port, origin, path, edit=None, rev=None, key=None):
    connection = http.client.HTTPConnection("127.0.0.1", port, timeout=15)
    headers = {"Origin": origin}
    body = None
    if edit:
        body = json.dumps(edit).encode()
        headers.update({"Content-Type": "application/json", "If-Match": f'"{rev}"',
                        "Idempotency-Key": key})
    try:
        connection.request("PUT" if edit else "GET", "/api/v1/" + path, body, headers)
        response = connection.getresponse()
        if response.status != 200:
            raise RuntimeError(f"HTTP {response.status} on {path}")
        return json.load(response)
    finally:
        connection.close()


def details(t):
    n = t["id"]
    return dict(kind=t["kind"], area=t.get("area") or "", priority=t["priority"],
                assignee=t.get("assignee") or "", due="", branch=t.get("branch") or "",
                repository="", sourceUrl=f"https://tfc-plans-fd2c.web.app/dev?task={n}",
                constraints="", autonomous=False, tags=[], related=[], feature=None,
                documents=[], planId="", orders=[], checklist=[
                    dict(id=f"tfc-{n}-{item['num']}", text=item["text"],
                         checked=item["done"], evidence="")
                    for item in t["checklist"]])


def plan(record, original, current):
    t = record["task"]
    d = details(t)
    for field in ("projectId", "taskId"):
        if current[field] != original[field]:
            raise ValueError("identity mismatch")
    if current.get("workspace"):
        expected = dict(original["fields"], criteria=[])
        unchanged = (current["workspace"]["details"] == d and current["fields"] == expected
                     and current["generation"] == 0 and current["status"] == "pending")
        return ("unchanged" if unchanged else "manual"), None
    if (current["status"] != "pending" or current["generation"] != 0
            or current["revision"] != original["revision"] or current["fields"] != original["fields"]):
        return "manual", None
    fields = dict(original["fields"])
    if not fields["title"].startswith(f"[TFC #{t['id']}] "):
        raise ValueError("missing source identity")
    # Only the exact synthetic criteria produced by the original transfer
    # are moved. Acceptance criteria edited by a human are never removed.
    expected = [("[x] " if item["done"] else "[ ] ") + str(item["num"]) + ". " + item["text"]
                for item in t["checklist"]]
    if expected != fields["criteria"]:
        return "manual", None
    fields["criteria"] = []
    return "enrich", dict(version=0, fields=fields, details=d)


def run(args):
    mapping = read(args.directory / "mapping.json")
    records = read(args.directory / "updated.json")
    if (len(mapping) != len(records) or set(mapping) != {str(x["task"]["id"]) for x in records}
            or len({tuple(x) for x in mapping.values()}) != len(records)):
        raise ValueError("duplicate or missing task mapping")
    counts = Counter()
    for x in records:
        n = x["task"]["id"]
        if type(n) is not int or n < 1:
            raise ValueError("invalid original task number")
        project, task = mapping[str(n)]
        if not all(re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}", i) for i in [project, task]):
            raise ValueError("invalid project or task")
        original = read(args.directory / f"task-{n}.response")
        if (original["projectId"], original["taskId"]) != (project, task):
            raise ValueError("receipt mismatch")
        path = f"projects/{project}/tasks/{task}"
        get = lambda: api(args.port, args.origin, path)
        current = get() if args.port else original
        action, edit = plan(x, original, current)
        if edit and args.apply:
            fp = hashlib.sha256(json.dumps([path, edit], sort_keys=True).encode()).hexdigest()
            try:
                api(args.port, args.origin, path + "/workspace", edit, current["revision"], "tfc-" + fp)
            except (OSError, http.client.HTTPException, RuntimeError):
                # The exact readback below is mandatory even after losing a response.
                pass
            observed = get()
            if (plan(x, original, observed)[0] != "unchanged" or observed["fields"] != edit["fields"]
                    or observed["generation"] != 0 or observed["status"] != "pending"):
                raise RuntimeError(f"unconfirmed amendment #{n}, reconcile before proceeding")
            action = "confirmed"
        counts[action] += 1
        counts["checklist"] += len(x["task"]["checklist"])
        counts["dependencies"] += len(original["fields"]["dependsOn"])
        for name in ("notes", "docs", "files"):
            counts["excluded_" + name] += len(x[name])
        print(f"#{n} {action} checklist={len(x['task']['checklist'])} deps={len(original['fields']['dependsOn'])}")
    print(json.dumps(counts, sort_keys=True))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path)
    parser.add_argument("--port", type=int, help="Local replica port, otherwise use original receipts")
    parser.add_argument("--origin", default="http://127.0.0.1:5187")
    parser.add_argument("--apply", action="store_true")
    options = parser.parse_args()
    if options.apply and not options.port:
        parser.error("--apply requires a local replica")
    run(options)
