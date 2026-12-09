#!/usr/bin/env python3
"""Semver from the public API: what bump the change since the last release tag needs, and whether a version gives it.

Reads PublicAPI.{Shipped,Unshipped}.txt (Microsoft.CodeAnalysis.PublicApiAnalyzers) and
AnalyzerReleases.{Shipped,Unshipped}.md (release tracking) under src/, now and at the last x.y.z tag.

  required                      print patch|minor|major and what drives it
  check [--version V] [--release] [--warn]
                                V (default: NEXT_VERSION, else the next patch) must bump at least as much as required.
                                --release: also no Unshipped entries left. --warn: report as a warning, exit 0.
  ship [--version V]            move Unshipped to Shipped (append-only), analyzer rules to "## Release V",
                                write NEXT_VERSION and any <VersionPrefix>; V defaults to the required bump.

Levels: removed or changed API, or a removed rule -> major; added API or a new rule -> minor; else patch.
Below 1.0.0 a breaking change needs only a minor bump. Canonical copy: stand-sure-org/Oui-DELIVER
.github/actions/api-semver-check/api-semver.py; the dotnet-release-prep skill keeps a copy.
"""
import argparse
import pathlib
import re
import subprocess
import sys

LEVELS = ["patch", "minor", "major"]
SEMVER = re.compile(r"^(\d+)\.(\d+)\.(\d+)$")


def git(*args, check=True):
    result = subprocess.run(["git", *args], capture_output=True, text=True)
    if check and result.returncode != 0:
        sys.exit(f"git {' '.join(args)} failed: {result.stderr.strip()}")
    return result.stdout


def parse(version):
    match = SEMVER.match(version.strip())
    if not match:
        sys.exit(f"'{version}' is not a major.minor.patch version")
    return tuple(int(p) for p in match.groups())


def last_tag(exclude=None):
    tags = [t for t in git("tag", "-l").split() if SEMVER.match(t) and t != exclude]
    return max(tags, key=parse) if tags else None


def files_now(name):
    return {str(p): p.read_text(encoding="utf-8-sig") for p in pathlib.Path("src").rglob(name)}


def files_at(tag, name):
    if tag is None:
        return {}
    paths = [p for p in git("ls-tree", "-r", "--name-only", tag, "--", "src").splitlines() if p.endswith("/" + name)]
    return {p: git("show", f"{tag}:{p}") for p in paths}


def entries(text):
    return [line.rstrip() for line in text.splitlines() if line.strip() and not line.startswith("#nullable")]


def api(read):
    """Each project's API (keyed by folder): Shipped, with Unshipped applied (*REMOVED* lines removed)."""
    shipped, unshipped = read("PublicAPI.Shipped.txt"), read("PublicAPI.Unshipped.txt")
    projects = {}
    for path, text in shipped.items():
        projects.setdefault(str(pathlib.PurePath(path).parent), set()).update(entries(text))
    for path, text in unshipped.items():
        project = projects.setdefault(str(pathlib.PurePath(path).parent), set())
        for line in entries(text):
            if line.startswith("*REMOVED*"):
                project.discard(line[len("*REMOVED*"):])
            else:
                project.add(line)
    return {(folder, line) for folder, lines in projects.items() for line in lines}


def rules(read):
    """Analyzer rule ids in force: every New Rules row minus every Removed Rules row, Shipped then Unshipped."""
    active = set()
    for name in ("AnalyzerReleases.Shipped.md", "AnalyzerReleases.Unshipped.md"):
        for text in read(name).values():
            section = None
            for line in text.splitlines():
                if line.startswith("### "):
                    section = line[4:].strip()
                    continue
                cell = line.split("|")[0].strip()
                if not re.match(r"^[A-Za-z]+\d+$", cell):
                    continue
                if section == "New Rules":
                    active.add(cell)
                elif section == "Removed Rules":
                    active.discard(cell)
    return active


def required(base):
    before_api, now_api = api(lambda n: files_at(base, n)), api(files_now)
    before_rules, now_rules = rules(lambda n: files_at(base, n)), rules(files_now)
    removed, added = before_api - now_api, now_api - before_api
    removed_rules, added_rules = before_rules - now_rules, now_rules - before_rules
    reasons = [f"removed or changed: {line}" for _, line in sorted(removed)]
    reasons += [f"removed rule: {r}" for r in sorted(removed_rules)]
    if reasons:
        return "major", reasons
    reasons = [f"added: {line}" for _, line in sorted(added)] + [f"new rule: {r}" for r in sorted(added_rules)]
    return ("minor", reasons) if reasons else ("patch", [])


def bump(base, level):
    major, minor, patch = parse(base) if base else (0, 0, 0)
    if level == "major" and major > 0:
        return f"{major + 1}.0.0"
    if level in ("major", "minor"):
        return f"{major}.{minor + 1}.0"
    return f"{major}.{minor}.{patch + 1}"


def declared(base, version):
    if base is None:
        return "major"
    b, v = parse(base), parse(version)
    if v <= b:
        return None
    return "major" if v[0] > b[0] else "minor" if v[1] > b[1] else "patch"


def unshipped_left():
    left = [p for p, t in files_now("PublicAPI.Unshipped.txt").items() if entries(t)]
    left += [p for p, t in files_now("AnalyzerReleases.Unshipped.md").items()
             if any(l.startswith("### ") for l in t.splitlines())]
    return left


def next_version_file():
    path = pathlib.Path("NEXT_VERSION")
    return path.read_text().strip() if path.exists() else None


def cmd_required(args):
    base = last_tag(args.exclude_tag)
    level, reasons = required(base)
    print(f"{level} (since {base or 'the start'})")
    for reason in reasons[:50]:
        print("  " + reason)
    if len(reasons) > 50:
        print(f"  ... {len(reasons) - 50} more")


def cmd_check(args):
    base = last_tag(args.exclude_tag)
    level, reasons = required(base)
    floor = bump(base, "patch")
    version = args.version or next_version_file() or floor
    if base and parse(version) <= parse(base):
        version = floor
    have = declared(base, version)
    # Below 1.0.0 a breaking change is a minor bump.
    need = "minor" if level == "major" and base and parse(base)[0] == 0 else level
    problems = []
    if LEVELS.index(have) < LEVELS.index(need):
        problems.append(f"{version} is a {have} bump from {base}, but the API change needs {need} "
                        f"(at least {bump(base, need)}). " + "; ".join(reasons[:5]))
    if args.release:
        problems += [f"unshipped entries left in {p}: run the release prep (ship) first" for p in unshipped_left()]
    for problem in problems:
        print(f"::{'warning' if args.warn else 'error'}::{problem}" if args.ci else problem)
    if not problems:
        note = f" (more than the {need} required)" if LEVELS.index(have) > LEVELS.index(need) else ""
        print(f"ok: {version} is a {have} bump from {base or 'nothing'}{note}")
    sys.exit(1 if problems and not args.warn else 0)


def cmd_ship(args):
    base = last_tag(args.exclude_tag)
    level, _ = required(base)
    version = args.version or bump(base, level)
    parse(version)
    for unshipped in pathlib.Path("src").rglob("PublicAPI.Unshipped.txt"):
        new = entries(unshipped.read_text(encoding="utf-8-sig"))
        if not new:
            continue
        shipped = unshipped.with_name("PublicAPI.Shipped.txt")
        removed = {l[len("*REMOVED*"):] for l in new if l.startswith("*REMOVED*")}
        old = [l for l in entries(shipped.read_text(encoding="utf-8-sig")) if l not in removed] if shipped.exists() else []
        lines = old + [l for l in new if not l.startswith("*REMOVED*") and l not in old]
        shipped.write_text("#nullable enable\n" + "\n".join(lines) + "\n")
        unshipped.write_text("#nullable enable\n")
        print(f"{shipped}: +{len(new) - len(removed)} -{len(removed)}")
    for unshipped in pathlib.Path("src").rglob("AnalyzerReleases.Unshipped.md"):
        text = unshipped.read_text(encoding="utf-8-sig").splitlines()
        body = [l for l in text if not l.startswith(";")]
        if not any(l.startswith("### ") for l in body):
            continue
        while body and not body[0].strip():
            body.pop(0)
        shipped = unshipped.with_name("AnalyzerReleases.Shipped.md")
        head = shipped.read_text(encoding="utf-8-sig").rstrip("\n") if shipped.exists() else "; Shipped analyzer releases"
        shipped.write_text(head + f"\n\n## Release {version}\n\n" + "\n".join(body).rstrip("\n") + "\n")
        unshipped.write_text("\n".join(l for l in text if l.startswith(";")) + "\n")
        print(f"{shipped}: Release {version}")
    pathlib.Path("NEXT_VERSION").write_text(version + "\n")
    print(f"NEXT_VERSION: {version}")
    for props in [*pathlib.Path(".").glob("Directory.Build.props"), *pathlib.Path("src").rglob("*.csproj")]:
        text = props.read_text(encoding="utf-8-sig")
        updated = re.sub(r"<VersionPrefix>[^<]*</VersionPrefix>", f"<VersionPrefix>{version}</VersionPrefix>", text)
        if updated != text:
            props.write_text(updated)
            print(f"{props}: VersionPrefix {version}")
    print(f"{level} release {version} (since {base or 'the start'})")


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--exclude-tag", help="ignore this tag when finding the last release (the tag being built)")
    sub = parser.add_subparsers(dest="command", required=True)
    sub.add_parser("required").set_defaults(run=cmd_required)
    check = sub.add_parser("check")
    check.add_argument("--version")
    check.add_argument("--release", action="store_true")
    check.add_argument("--warn", action="store_true")
    check.add_argument("--ci", action="store_true", help="GitHub Actions annotations")
    check.set_defaults(run=cmd_check)
    ship = sub.add_parser("ship")
    ship.add_argument("--version")
    ship.set_defaults(run=cmd_ship)
    args = parser.parse_args()
    args.run(args)


if __name__ == "__main__":
    main()
