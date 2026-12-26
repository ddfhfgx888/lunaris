"""Run on the Linux host, outside the application and the source checkout."""
import argparse
import json
import pathlib
import re
import subprocess
import time


def run(*args):
    return subprocess.check_output(args, text=True, timeout=1800).strip()


def publish(directory, **fields):
    temp = directory / ".status.tmp"
    with temp.open("x") as f:
        json.dump(dict(fields, checked=int(time.time())), f)
    temp.replace(directory / "status.json")


def discover(args):
    if args.image:
        compose = ["docker", "compose", "-f", str(args.compose)]
        container = run(*compose, "ps", "-q", "backend")
        current = run("docker", "inspect", "-f", "{{.Image}}", container)
        run("docker", "pull", args.image)
        latest = run("docker", "image", "inspect", "-f", "{{.Id}}", args.image)
        digest = json.loads(run("docker","image","inspect","-f","{{json .RepoDigests}}",args.image))
        pinned = next(d for d in digest if d.split("@")[0] == args.image.rsplit(":",1)[0])
        if run("docker","image","inspect","-f","{{.Id}}",pinned) != latest:
            raise ValueError("image changed")
        return current, latest, pinned
    git = ["git", "-C", str(args.source)]
    if run(*git, "status", "--porcelain"):
        raise ValueError("dirty working tree")
    run(*git, "fetch", "--tags", "origin")
    current = run(*git, "rev-parse", "HEAD")
    tags = run(*git, "tag", "--sort=-v:refname").splitlines()
    tag = next(t for t in tags if re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+", t))
    latest = run(*git, "rev-parse", tag + "^{commit}")
    run(*git, "merge-base", "--is-ancestor", current, latest)
    if args.verify:
        run(*git, "verify-tag", tag)
    return current, latest, tag


def poll(args):
    request = args.queue / "request"
    current, latest, label = discover(args)
    if not request.exists():
        publish(args.queue, current=current, latest=latest, label=label,
                state="available" if current != latest else "current")
        return
    if not request.is_file() or request.is_symlink() or request.stat().st_size>100:
        raise ValueError('invalid request')
    expected = request.read_text().strip()
    request.unlink()
    if current == latest or expected != latest:
        raise ValueError("stale request")
    publish(args.queue, current=current, latest=latest, label=label, state="installing")
    run(str(args.backup))
    if args.image:
        override = json.dumps({"services":{"backend":{"image":label}}})
        subprocess.run(["docker","compose","-f",str(args.compose),"-f","-","up","-d",
                        "--no-deps","--no-build","--wait","backend"],
                       text=True, input=override, check=True, timeout=600)
    else:
        run("git","-C",str(args.source),"merge","--ff-only",latest)
        run(str(args.source / "deploy/native/install.sh"))
    run(str(args.health))
    publish(args.queue, current=latest, latest=latest, label=label, state="current")


def main():
    parser = argparse.ArgumentParser()
    group = parser.add_mutually_exclusive_group(required=True)
    group.add_argument("--source", type=pathlib.Path)
    group.add_argument("--image",help="namespace/image:tag")
    parser.add_argument("--compose", type=pathlib.Path)
    parser.add_argument("--verify",action="store_true")
    for name in ("queue","backup","health"):
        parser.add_argument("--"+name, required=True, type=pathlib.Path)
    args = parser.parse_args()
    if args.image and (not args.compose or ":" not in args.image):
        parser.error("provide --compose and an explicit image tag")
    if not (args.backup.is_absolute() and args.health.is_absolute()):
        parser.error("absolute executable paths required")
    if not args.queue.is_dir():
        parser.error("create queue first")
    due = 0
    while True:
        if time.monotonic() >= due or (args.queue/"request").exists():
            try:
                poll(args)
            except Exception:
                import traceback
                traceback.print_exc()
                (args.queue/"request").unlink(missing_ok=True)
                publish(args.queue, state="failed")
                # Stop until an operator has checked data, code and health.
                raise
            due = time.monotonic()+3600
        time.sleep(10)


if __name__ == "__main__":
    main()
