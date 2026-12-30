# /// script
# requires-python = ">=3.11"
# dependencies = ["openapi-spec-validator==0.7.2", "jsonschema[format]==4.25.1", "protobuf==6.33.5", "pyyaml==6.0.3"]
# ///
"""Check wire examples and cross-boundary invariants without running any service."""
import json
from pathlib import Path
import subprocess
import tempfile

import yaml
from google.protobuf import descriptor_pb2
from jsonschema import Draft202012Validator as Validator, FormatChecker
from openapi_spec_validator import validate

root = Path(__file__).resolve().parent


def read(name):
    return json.loads((root / name).read_text())


def check(schema, value, valid=True):
    errors = list(Validator(schema, format_checker=FormatChecker()).iter_errors(value))
    if bool(errors) == valid:
        raise ValueError((errors[0].message if errors else "unexpectedly valid", value))


config = read("worker/v1/config.schema.json")
Validator.check_schema(config)
local = yaml.safe_load((root / "worker/v1/local.yaml").read_text())
connected = yaml.safe_load((root / "worker/v1/connected.yaml").read_text())
check(config, local)
check(config, connected)
assert "backend" not in local
check(config, {**local, "tasks": {"driver": "postgres", "dsnRef": "postgres://plain"}}, False)
check(config, {**local, "worker": {**local["worker"], "maxContractors": 0}}, False)
check(config, {**connected, "backend": {**connected["backend"], "events": "ws://example.org"}}, False)
check(config, {**local, "unknown": True}, False)

api = yaml.safe_load((root / "panel/v1/openapi.yaml").read_text())
validate(api)
models = api["components"]["schemas"]
example = read("fixtures/panel.json")


def model(name):
    return {"components": api["components"], "$ref": "#/components/schemas/" + name}


for name, value in example.items():
    check(model(name), value)
check(model("AnalyticsSummary"), {"items": []})
sample = dict(model="fixture", harness="opencode", origin="live", requests=0,
              calls=2, errors=0, passed=0, failed=0, ttftP95Ms=None, outputTokens=None)
check(model("AnalyticsItem"), sample)
check(model("AnalyticsSummary"), {"exportedAt": "2026-12-29T13:00:00Z", "items": [
    dict(sample, unknownCalls=1, reroutedCalls=2, unmatchedCalls=0, ttftSamples=1,
         tokenSamples=1, knownOutputTokens=23)]})
check(model("AnalyticsItem"), dict(sample, unknownCalls=-1), False)
check(model("AnalyticsSummary"), {"items": [], "incomplete": True})
check(model("AnalyticsSummary"), {"items": [], "incomplete": False}, False)
check(model("AnalyticsSummary"), {"items": [], "marker": "private"}, False)
for field in ("workerId", "adapter", "connectionString"):
    check(model("Task"), {**example["Task"], field: "hidden"}, False)
check(model("TaskFields"), {**example["TaskFields"], "status": "done"}, False)
check(model("Task"), {**example["Task"], "status": "verified"})
module_request = {"action":"configureAttachments","expectedEpoch":"boot","source":"local","expectedRevision":"1"}
check(model("CommandRequest"), module_request)
for bad in ({"source":"https://external.invalid"}, {"expectedRevision":"0"}, {"projectId":"site"}, {"path":"/tmp"}):
    check(model("CommandRequest"), {**module_request,**bad}, False)
check(model("TaskCapabilities"), {"workspace": True, "attachments": False})
check(model("TaskCapabilities"), {"workspace": False}, False)
member = dict(id="mechanics", title="Mechanics", branch="work", policy="together", position=1, size=3)
check(model("TaskFeature"), member)
for extra in (dict(position=0), dict(policy="always"), dict(size=257), dict(verified=True)):
    check(model("TaskFeature"), {**member, **extra}, False)
attachment = dict(id="upload-1", name="stand.txt", purpose="diagnostic", mediaType="text/plain",
                  sha256="f" * 64, sizeBytes=123)
check(model("TaskEdit"), dict(version=0, fields=example["TaskFields"], attachment=attachment))
check(model("TaskEdit"), dict(version=2, attachments=[attachment], detachIds=["old"]))
check(model("TaskEdit"), dict(version=2, detachIds=["old", "old"]), False)
details = dict(kind="feature", area="", priority=1, assignee="", due="", branch="work",
               repository="", sourceUrl="", constraints="", autonomous=False, tags=[], related=[],
               checklist=[], documents=[], planId="", feature=member, orders=[])
full = dict(version=0, fields=example["TaskFields"], details=details, attachments=[attachment])
check(model("TaskFullCreate"), full)
for extra in (dict(version=1), dict(cancel=True), dict(attachment=attachment), dict(detachIds=["other"])):
    check(model("TaskFullCreate"), {**full, **extra}, False)
for missing in ("fields", "version", "details"):
    check(model("TaskFullCreate"), {key: value for key, value in full.items() if key != missing}, False)
for extra in (dict(sha256="0"), dict(sizeBytes=8388609), dict(purpose="result"), dict(uri="private")):
    check(model("TaskAttachment"), {**attachment, **extra}, False)
check(model("TaskEdit"), dict(version=1, note=dict(kind="observation", text="stand ready")))
for extra in (dict(status="verified"), dict(implementation={}), dict(receipts=[]), dict(author="other"),
              dict(note=dict(kind="observation", text="test", actor="other")), dict(archived=True)):
    check(model("TaskEdit"), {"version": 1, **extra}, False)
for path, verb, op in (("task-capabilities", "get", "taskCapabilities"),
                       ("task-uploads", "post", "uploadTaskAttachment"),
                       ("tasks/full", "post", "createFullTask"),
                       ("tasks/{taskId}/workspace", "put", "amendTask"),
                       ("tasks/{taskId}/attachments/{artifactId}/content", "get", "downloadTaskAttachment")):
    endpoint = api["paths"]["/projects/{projectId}/" + path]
    assert set(endpoint) == {verb} and endpoint[verb]["operationId"] == op
check(model("CommandRequest"), {"action": "cancelAttempt", "expectedEpoch": "boot7"}, False)
check(model("CommandRequest"), {"action": "resume"}, False)
prefs = dict(home="site", favorites=["site"], order=["app", "site"], sort="manual")
check(model("ProjectPreferencesInput"), prefs)
check(model("ProjectPreferencesInput"), {**prefs, "home": "", "sort": "recent"})
for extra in (dict(order=["a", "a"]), dict(home="../"), dict(sort="unknown"), dict(actor="other")):
    check(model("ProjectPreferencesInput"), {**prefs, **extra}, False)
check(model("ProjectPreferencesRevision"), dict(revision="2"))
check(model("Project"), dict(projectId="site", name="Site", favorite=True, position=0,
                             isDefault=True, lastActivityAt="2026-12-30T00:00:00Z"))
check(model("ArchiveInput"), {"archived": True})
check(model("ArchiveInput"), {"archived": "false"}, False)
check(model("ArchiveInput"), {"archived": True, "delete": True}, False)
check(model("ArchiveState"), {"archived": False, "revision": "1"})
check(model("ArchiveState"), {"archived": True, "revision": "0"}, False)
profiles = api["paths"]["/repository-profiles"]
assert set(profiles) == {"get", "post"}
for verb, op, response in (("get", "listRepositoryProfiles", "RepositoryProfilePage"),
                           ("post", "connectRepository", "RepositoryProfile")):
    operation = profiles[verb]
    assert operation["operationId"] == op
    assert operation["responses"]["200"]["content"]["application/json"]["schema"] == {"$ref": "#/components/schemas/" + response}
body = profiles["post"]["requestBody"]
assert body["required"] and body["content"]["application/json"]["schema"] == {"$ref": "#/components/schemas/RepositoryInput"}
repo = example["RepositoryInput"]
profile = example["RepositoryProfile"]
page = example["RepositoryProfilePage"]
assert page["items"] == [profile] and all(profile[k] == v for k, v in repo.items())
access = {"id": "my-access", "repository": repo["repository"], "canPublish": True}
check(model("RepositoryProfilePage"), {**page, "accesses": [access]})
for extra in ({"repository": "https://git.example.org/acme/demo.git"}, {"token": "secret"},
              {"repository": "https://github.com/acme/demo"}, {"id": "my access"}, {"canPublish": "yes"}):
    check(model("RepositoryProfilePage"), {**page, "accesses": [{**access, **extra}]}, False)
for name, record in (("RepositoryInput", repo), ("RepositoryProfile", profile)):
    private = {**record, "accessId": access["id"]}
    check(model(name), private)
    check(model(name), {**private, "remoteBranch": "forge/feature/one", "revision": 1})
    check(model(name), {**record, "remoteBranch": "forge/job"}, False)
    check(model(name), {**private, "repository": "local:alias"}, False)
    for branch in ("main", "forge/", "forge/../invalid", "forge/a.lock", "forge/a//b", "forge/" + "a" * 195):
        check(model(name), {**private, "remoteBranch": branch}, False)
    for rev in (0, "1", 1.5, 9007199254740992):
        check(model(name), {**private, "revision": rev}, False)
check(model("RepositoryInput"), {**repo, "repository": "https://git.example.org/team/sub-group/project.git", "branch": "work"})
check(model("RepositoryInput"), {**repo, "repository": "local:demo", "branch": "feature/one", "timeoutSeconds": 30})
check(model("RepositoryInput"), {**repo, "paths": [f"file{i}" for i in range(64)], "timeoutSeconds": 900})
for name, record in (("RepositoryInput", repo), ("RepositoryProfile", profile),
                     ("RepositoryProfilePage", page), ("RepositoryEnvironment", page["environments"][0])):
    for field in record:
        check(model(name), {k: v for k, v in record.items() if k != field}, False)
    check(model(name), {**record, "argv": ["sh"]}, False)
for name, record in (("RepositoryInput", repo), ("RepositoryProfile", profile)):
    for field, values in {
        "projectId": ["Upper", "a" * 42, "a.b"], "route": ["../x"], "environment": [" "], "check": ["go test"],
        "branch": ["HEAD", "refs/heads/main", "../bad", "--upload-pack", "bad.lock", "x//y"],
        "repository": ["local:../demo", "https://github.com/o/..", "http://github.com/o/r",
                       "https://user@github.com/o/r", "https://github.com/o/r?token=test",
                       "https://github.com/o/r#ref", "https://git.example.org:443/o/r", "file:///tmp/repo",
                       "https://git.invalid/o/r%2Fx", "https://git.invalid/o/a..b", "https://127.0.0.1/o/r",
                       "https://git.invalid/no-group", "https://git.invalid/o/" + "a" * 512],
        "paths": [[], ["a"] * 2, [f"file{i}" for i in range(65)], ["../x"], ["/x"], ["a/./b"], ["a//b"],
                  ["a/"], ["*.go"], [".Git/config"], ["a\\b"], ["a:b"], ["x\n"]],
        "timeoutSeconds": [29, 901, 31.5, "30"],
    }.items():
        for value in values:
            check(model(name), {**record, field: value}, False)
check(model("RepositoryInput"), profile, False)
for extra in ({"state": "starting"}, {"deliveryBranch": "main"}, {"commit": "f" * 39}, {"commit": "x" * 40}):
    check(model("RepositoryProfile"), {**profile, **extra}, False)
for extra in ({"routes": ["writer", "writer"]}, {"checks": ["run me"]}, {"name": ""}):
    check(model("RepositoryProfilePage"), {**page, "environments": [{**page["environments"][0], **extra}]}, False)

provider = dict(name="Primary", format="openai-chat", baseUrl="https://example.org/v1", enabled=True)
check(model("GatewayInput"), dict(provider, apiKey="fixture"))
check(model("GatewayInput"), dict(provider, keyRef="env:KEY", adopt={"old": 1}))
for extra in (dict(model="one"), dict(apiKey="fixture", keyRef="env:KEY"), dict(keyRef="local:x"), dict(apiKey="")):
    check(model("GatewayInput"), dict(provider, **extra), False)
saved = dict(provider, keyRef="local:" + "f"*32, revision=1, id="a", count=30, detail="listed", checkedAt="2026-12-27T00:00:00Z")
check(model("Gateway"), saved)
check(model("Gateway"), dict(saved, apiKey="fixture"), False)
matrix = api["paths"]["/model-matrix"]
assert set(matrix) == {"get"} and matrix["get"]["operationId"] == "getModelMatrix"
item = example["ModelMatrix"]["items"][0].copy()
observations = item.pop("inference")
check(model("ModelMatrixItem"), item)
for serving in ("live", "sleeping", "coming_soon", "unknown"):
    check(model("ModelMatrixItem"), {**item, "serving": serving})
check(model("ModelMatrixItem"), {**item, "serving": "provider-private"}, False)
observation = observations[0]
distribution = {"samples": 1, "median": 8.5, "p95": None, "lastAt": observation["observedAt"]}
speed = {"calls": 2, "successes": 1, "tokensPerSecond": distribution}
wire = {"calls": 3, "errors": 1, "unknown": 0, "outputTokens": None, "ttftP95Ms": None, "speed": speed}
check(model("ModelMatrixItem"), {**item, "inference": [{**observation, "stats": wire}]})
for bad in [{"median": -1}, {"samples": 0}, {"p95": -1}, {"lastAt": None}, {"prompt": "private"}]:
    check(model("SpeedStats"), {**speed, "tokensPerSecond": {**distribution, **bad}}, False)
check(model("InferenceObservation"), observation)
for reason in ("http_429", "wake_limit", "free_capacity_full"):
    check(model("InferenceObservation"), {**observation, "reason": reason, "status": "error"})
check(model("InferenceObservation"), {**observation, "reason": "deadline_exceeded", "status": "unknown"})
check(model("InferenceObservation"), {**observation, "reason": "provider details"}, False)
for field in observation:
    check(model("InferenceObservation"), {k: v for k, v in observation.items() if k != field}, False)
for extra in ({"status": "done"}, {"harness": ""}, {"observedAt": None}, {"retryAfter": 60},
              {"retryAfter": "later"}, {"url": "private"}, {"detail": "prompt"}, {"keyRef": "env:TEST"}):
    check(model("ModelMatrixItem"), {**item, "inference": [{**observation, **extra}]}, False)
check(model("ModelMatrixItem"), {**item, "status": "unknown", "observedAt": None})
for field in item:
    check(model("ModelMatrixItem"), {k: v for k, v in item.items() if k != field}, False)
for extra in ({"keyRef": "env:TEST"}, {"baseUrl": "hidden"}, {"status": "running"},
              {"observedAt": "yesterday"}, {"detail": ""}):
    check(model("ModelMatrixItem"), {**item, **extra}, False)
for tier in ("S", "A", "B", "C", "specialist", "", "D", "s", 1, None):
    check(model("TierChange"), {"tier":tier, "tierRevision":0}, tier in ("S", "A", "B", "C", "specialist", ""))
check(model("TierChange"), {"tier":"S", "tierRevision":-1}, False)
check(model("ModelMatrixItem"), {**item,"tier":"S","tierRevision":1})
check(model("ModelMatrixItem"), {**item,"tier":"D"}, False)
route_fields = example["RouteFields"]
pool = {**route_fields,"connections":[],"gateways":["first","second"],"fallbackOnLimit":False,"minTier":"A"}
check(model("RouteFields"),pool)
delegated = {**pool,"harness":"opencode","delegate":True}
check(model("RouteFields"),delegated)
check(model("Route"),{**delegated,"id":"cloud","revision":2})
check(model("RouteFields"),{**delegated,"harness":"codex"},False)
for extra in ({"gateways":[]},{"gateways":["first","first"]},{"minTier":"D"},{"connections":["x"]},{"fallbackOnLimit":True},{"delegate":"true"}):
    check(model("RouteFields"),{**pool,**extra},False)
route = {**route_fields, "id": "writer", "revision": 1}
check(model("RoutePage"), {"items": [route]})
check(model("Route"), route_fields, False)
for extra in ({"id": "writer"}, {"revision": 1}, {"keyRef": "env:TEST"}, {"connections": ["x", "x"]},
              {"connections": []}, {"maxCalls": 0}, {"timeoutSeconds": 86401}):
    check(model("RouteFields"), {**route_fields, **extra}, False)
for field in ("apiKey", "keyRef", "baseUrl", "running"):
    check(model("Route"), {**route, field: "hidden"}, False)
for path, operations in api["paths"].items():
    if "/tasks" in path:
        assert path.startswith("/projects/{projectId}/tasks")
    for verb, spec in operations.items():
        headers = {p["name"] for p in spec["parameters"] if p["in"] == "header" and p["required"]}
        if verb != "get":
            assert "Idempotency-Key" in headers
        if verb in ("put", "delete"):
            assert "If-Match" in headers

panel = read("panel/v1/stream.schema.json")
worker = read("worker/v1/events.schema.json")
for schema in (panel, worker):
    Validator.check_schema(schema)


def stream(schema, name, sides):
    frames = read("fixtures/" + name + ".json")
    for frame, side in zip(frames, sides, strict=True):
        check(schema, frame)
        check({"$defs": schema["$defs"], "$ref": "#/$defs/" + side}, frame)
    return frames


tasks = stream(panel, "panel-stream", ["client", "server", "server"])
live = stream(panel, "live-stream", ["client"] + ["server"] * 3)
ingest = stream(worker, "worker-stream", ["worker", "backend"] + ["worker"] * 4 + ["backend"])
assert tasks[0]["after"] == example["TaskPage"]["cursor"]
assert live[0]["after"] == example["Session"]["cursor"]
assert tasks[2]["revision"] == example["Task"]["revision"]
assert [int(f["seq"]) for f in ingest if "seq" in f] == [1, 2, 3, 4]
assert ingest[-1]["through"] == ingest[-2]["seq"]
assert live[2]["line"]["eventId"] == live[3]["line"]["eventId"]
assert int(live[3]["line"]["revision"]) > int(live[2]["line"]["revision"])
check(panel, {**tasks[-1], "scope": {"workerId": "w1"}}, False)
check(worker, {**ingest[3], "seq": 0}, False)
check(worker, {**ingest[3], "type": "task.upsert"}, False)
check(worker, {**ingest[4], "value": example["Session"]}, False)
for title in ("SessionLine", "Attempt", "Module", "Metrics"):
    key = "session.line" if title == "SessionLine" else title.lower() + ".upsert"
    field = "line" if title == "SessionLine" else "value"
    assert worker["$defs"][key]["properties"][field] == models[title]
assert panel["$defs"]["session.line"]["properties"]["line"] == models["SessionLine"]

with tempfile.TemporaryDirectory() as tmp:
    out = Path(tmp) / "control.pb"
    subprocess.run(["protoc", "-I", str(root), "--descriptor_set_out=" + str(out),
                    "worker/v1/control.proto"], check=True, cwd=root)
    proto = descriptor_pb2.FileDescriptorSet.FromString(out.read_bytes()).file[0]
    hello = next(m for m in proto.message_type if m.name == "Hello")
    assert any(f.name == "task_authority_id" and f.number == 6 for f in hello.field)
    command = next(m for m in proto.message_type if m.name == "Command")
    assert any(f.name == "configure_attachments" and f.number == 7 for f in command.field)
    rpc = proto.service[0].method[0]
    assert rpc.name == "Connect" and rpc.client_streaming and rpc.server_streaming
    phases = {v.name.removeprefix("PHASE_").lower() for v in proto.enum_type[0].value[1:]}
    assert phases | {"pending"} == set(models["Command"]["properties"]["status"]["enum"])
print("OK: YAML profiles, OpenAPI, panel and worker streams, protobuf, fixtures and negative examples")
