"""Build, verify and switch a standalone Forge Spirits web panel."""
import argparse
import fcntl
import hashlib
import io
import json
import os
from pathlib import Path
import re
import runpy
import stat
import subprocess
import tempfile
import time
import zipfile

HERE = Path(__file__).resolve().parent
release = runpy.run_path(str(HERE / "release.py"))
require = release["require"]
regular = release["regular"]
ASSET = re.compile(r"assets/[A-Za-z0-9_-]+\.(?:js|css|svg|woff2)")
LIMIT = 32 * 1024**2
FORMAT = "forge-spirits-panel-v1"


def sha(data):
    return hashlib.sha256(data).hexdigest()


def encode(obj):
    return (json.dumps(obj, sort_keys=True, ensure_ascii=False) + "\n").encode()


def identity(version, source, backend):
    require(re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+", version), "invalid panel version")
    for value in (source, backend):
        require(re.fullmatch("[a-f0-9]{40}", value), "expected full commit")
    return dict(format=FORMAT, version=version, source=source, backend=backend)


def validate(files):
    require(len({name.casefold() for name in files}) == len(files), "conflicting asset names")
    require("index.html" in files and all(name == "index.html" or ASSET.fullmatch(name)
            for name in files), "unexpected panel files")
    html = files["index.html"].decode()
    refs = re.findall(r'(?:src|href)="([^"]+)"', html)
    require(any(ref.endswith(".js") for ref in refs) and
            all(ref.startswith("/assets/") and ref[1:] in files for ref in refs),
            "missing or unversioned index asset")


def package(dist, notices, dependencies, meta):
    files = {}
    for path in sorted(dist.rglob("*")):
        if path == dist / "assets" and not path.is_symlink():
            continue
        files[path.relative_to(dist).as_posix()] = regular(path, LIMIT).read_bytes()
    validate(files)
    marker = f'<meta name="forge-panel" content="{meta["version"]} {meta["source"]}">\n  '
    require(files["index.html"].count(b"</head>") == 1, "missing head")
    files["index.html"] = files["index.html"].replace(b"</head>", marker.encode() + b"</head>")
    data = io.BytesIO()
    with zipfile.ZipFile(data, "w") as archive:
        def add(name, raw):
            archive.writestr(zipfile.ZipInfo(name), raw, compress_type=zipfile.ZIP_DEFLATED)
        add("panel.json", encode(meta))
        add("DEPENDENCIES.json", encode(dependencies))
        for path in sorted(notices.iterdir()):
            add("licenses/" + path.name, regular(path, LIMIT).read_bytes())
        for name, raw in files.items():
            add("ui/" + name, raw)
    return data.getvalue()


def unpack(raw, meta):
    # Never extract archive paths. Only validated static file bytes reach the live tree.
    with zipfile.ZipFile(io.BytesIO(raw)) as archive:
        names = archive.namelist()
        require(len(set(names)) == len(names) <= 2048 and
                sum(item.file_size for item in archive.infolist()) <= LIMIT, "duplicate or oversized entry")
        require(archive.read("panel.json") == encode(meta), "wrong panel version, source or Backend")
        require("DEPENDENCIES.json" in names and any(n.startswith("licenses/") for n in names),
                "missing dependency inventory")
        files = {}
        for name in names:
            if name in ("panel.json", "DEPENDENCIES.json") or re.fullmatch(r"licenses/[\w.-]+", name):
                continue
            require(name.startswith("ui/"), "unexpected archive entry")
            files[name[3:]] = archive.read(name)
            require(files[name[3:]], "empty panel file")
        validate(files)
        return files


def build(args):
    def git(*cmd):
        return subprocess.check_output(["git", *cmd], cwd=HERE.parent).decode().strip()
    source = git("rev-parse", "HEAD")
    meta = identity(args.version, source, args.backend)
    git("diff", "--quiet", source, "--")
    git("diff", "--quiet", args.backend, source, "--", "contracts/panel/v1")
    with tempfile.TemporaryDirectory() as work:
        root = Path(work).resolve()
        src = root / "frontend"
        git("archive", "-o", str(root / "src.tar"), source, "frontend", "contracts")
        subprocess.run(["tar", "-xf", "src.tar"], cwd=root, check=True)
        subprocess.run(["npm", "ci", "--no-audit", "--no-fund", "--ignore-scripts"], cwd=src, check=True)
        subprocess.run(["npm", "run", "build"], cwd=src, check=True)
        notices = root / "licenses"
        notices.mkdir()
        dependencies = runpy.run_path(str(HERE / "inventory.py"))["frontend"](src, notices)
        raw = package(src / "dist", notices, dependencies, meta)
        unpack(raw, meta)
        with args.archive.open("xb") as out:
            out.write(raw)
        print(json.dumps(dict(meta, sha256=sha(raw))))


def verified(args):
    meta = identity(args.version, args.source, args.backend)
    raw = regular(args.archive, LIMIT).read_bytes()
    sig = regular(Path(str(args.archive) + ".sig"), 4096).read_bytes()
    release["verify_bytes"](raw, sig, args.key, args.fingerprint, FORMAT, args.purpose)
    return meta, unpack(raw, meta)


def directory(path):
    info = path.lstat()
    require(stat.S_ISDIR(info.st_mode) and info.st_uid == os.geteuid() and
            not info.st_mode & 0o022, f"untrusted directory: {path}")


def sync_directory(path):
    fd = os.open(path, os.O_RDONLY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def atomic(path, data, mode):
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as tmp:
        pending = Path(tmp.name)
        try:
            tmp.write(data)
            tmp.flush()
            os.fchmod(tmp.fileno(), mode)
            os.fsync(tmp.fileno())
            os.replace(pending, path)
            sync_directory(path.parent)
        finally:
            pending.unlink(missing_ok=True)


def baseline(root, base):
    # BUILD and SHA256SUMS are from the independently verified full release.
    manifest = {}
    for line in regular(base / "SHA256SUMS", LIMIT).read_text().splitlines():
        digest, name = line.split("  ./", 1)
        require(name not in manifest and re.fullmatch("[0-9a-f]{64}", digest), "invalid base manifest")
        manifest[name] = digest
    build = regular(base / "BUILD", 4096).read_bytes()
    require(sha(build) == manifest["BUILD"], "base metadata mismatch")
    binary = "bin/forge-backend-shared"
    require(sha(regular(root / binary, 512 * 1024**2).read_bytes()) == manifest[binary], "Backend mismatch")
    backend = dict(line.split("=", 1) for line in build.decode().splitlines())["source"]
    assets = {k[3:]: v for k, v in manifest.items() if k.startswith("ui/") and k != "ui/index.html"}
    return backend, manifest["ui/index.html"], assets


def snapshot(meta, html, assets):
    return dict(**meta, index=sha(html), html=html.decode(), assets=assets)


def check_assets(ui, record):
    for name, digest in record["assets"].items():
        require(ASSET.fullmatch(name) or name == "spirit.svg", "invalid stored asset")
        require(sha(regular(ui / name, LIMIT).read_bytes()) == digest, f"changed asset: {name}")


def check_process(root, pid):
    proc = Path("/proc") / str(pid)
    require((proc / "exe").samefile(root / "bin/forge-backend-shared"), "wrong running Backend")
    for descriptor in (proc / "fd").iterdir():
        try:
            if descriptor.samefile(root / "ui"):
                return
        except FileNotFoundError:
            continue  # An unrelated request closed its descriptor.
    raise ValueError("running Backend has a different static directory")


def switch(args, candidate=None):
    root = args.root
    ui = root / "ui"
    require(root.is_absolute() and root.resolve(strict=True) == root and not (root / "SHA256SUMS").exists(),
            "use an absolute, mutable installation directory")
    for path in (root, root / "bin", ui, ui / "assets"):
        directory(path)
    fd = os.open(ui, os.O_RDONLY)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        backend, original, assets = baseline(root, args.base)
        require(re.fullmatch("[a-f0-9]{40}", backend), "invalid Backend source")
        if args.pid is not None:
            check_process(root, args.pid)
        history = root / ".panel-history" / backend
        index = regular(ui / "index.html", LIMIT)
        html = index.read_bytes()
        current = sha(html)

        def lookup(digest):
            require(re.fullmatch("[a-f0-9]{64}", digest), "invalid index digest")
            record = json.loads(regular(history / (digest + ".json"), LIMIT).read_bytes())
            require(record["backend"] == backend and record["index"] == sha(record["html"].encode()) == digest,
                    "invalid panel history")
            return record

        if history.parent.exists():
            directory(history.parent)
        if history.exists():
            directory(history)
        if current == original:
            active = snapshot(dict(backend=backend, source=backend, version="bundled"), html, assets)
        else:
            active = lookup(current)
        # A missing chunk in the active release must not prevent recovery.
        if args.command != "rollback":
            check_assets(ui, active)
        if args.command == "status":
            return active
        if candidate:
            meta, files = candidate
            require(meta["backend"] == backend, "incompatible Backend")
            target = snapshot(meta, files["index.html"], {k: sha(v) for k, v in files.items() if k != "index.html"})
        else:
            target = lookup(args.to)
            check_assets(ui, target)
            files = {}
        if current == target["index"]:
            return active
        require(current == args.expect, "stale index, check status")
        missing = []
        for name, digest in target["assets"].items():
            path = ui / name
            if path.exists() or path.is_symlink():
                require(sha(regular(path, LIMIT).read_bytes()) == digest, f"asset collision: {name}")
            else:
                missing.append(name)
        for name in missing:
            atomic(ui / name, files[name], 0o644)
        # Both receipts must survive a lost reply or crash on either side of the rename.
        history.mkdir(mode=0o700, parents=True, exist_ok=True)
        sync_directory(root)
        sync_directory(history.parent)
        for record in (active, target):
            atomic(history / (record["index"] + ".json"), encode(record), 0o600)
        # ServeContent compares If-Modified-Since at whole-second resolution.
        delay = int(index.stat().st_mtime) + 1 - time.time()
        require(delay <= 2, "index timestamp is in the future")
        if delay > 0:
            time.sleep(delay)
        if args.pid is not None:
            check_process(root, args.pid)
        require(sha(index.read_bytes()) == current, "concurrent index change")
        atomic(index, target["html"].encode(), 0o644)
        return target
    finally:
        os.close(fd)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    for name in ("build", "verify", "status", "install", "rollback"):
        sub = commands.add_parser(name)
        if name in ("build", "verify", "install"):
            sub.add_argument("archive", type=Path)
            sub.add_argument("--version", required=True)
            sub.add_argument("--backend", required=True)
        if name in ("verify", "install"):
            sub.add_argument("--source", required=True)
            sub.add_argument("--key", type=Path, required=True)
            sub.add_argument("--fingerprint", required=True)
            sub.add_argument("--purpose", required=True, choices=["test", "candidate", "release"])
        if name in ("status", "install", "rollback"):
            sub.add_argument("--root", type=Path, required=True)
            sub.add_argument("--base", type=Path, required=True)
            sub.add_argument("--pid", type=int, help="verify the live Linux Backend and its open UI directory")
        if name in ("install", "rollback"):
            sub.add_argument("--expect", required=True)
        if name == "rollback":
            sub.add_argument("--to", required=True)
    args = parser.parse_args()
    os.umask(0o077)
    try:
        if args.command == "build":
            return build(args)
        candidate = verified(args) if args.command in ("verify", "install") else None
        if args.command == "verify":
            print(json.dumps(candidate[0]))
            return
        record = switch(args, candidate)
        print(json.dumps({k: v for k, v in record.items() if k not in ("assets", "html")}))
    except (OSError, KeyError, ValueError, zipfile.BadZipFile, subprocess.SubprocessError) as error:
        parser.exit(1, f"rejected: {error}\n")


if __name__ == "__main__":
    main()
