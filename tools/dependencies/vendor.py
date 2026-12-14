"""Synchronize browser assets on the updater's rolling pull request.

Run only trusted default-branch code. Read the proposed lock as data, verify
the two npm archives, and never check out the PR or execute package scripts.
"""
import base64
import hashlib
import io
import json
import os
from pathlib import Path
import re
import subprocess
import tarfile
import urllib.request

BRANCH = "deps/upd"
BOT = "upd-dependency-automation[bot]"
LIB = Path("internal/api/static/lib")
PACKAGES = {"hls.js": "hls", "htmx.org": "htmx"}


def gh(*args, payload=None):
    data = None if payload is None else json.dumps(payload).encode()
    return subprocess.check_output(["gh", *args], input=data, timeout=60)


def download(url):
    with urllib.request.urlopen(url, timeout=30) as response:
        return response.read(16 * 1024 * 1024)


def assets(lock, fetch=download):
    result = {}
    packages = lock["packages"]
    for package, stem in PACKAGES.items():
        pin = packages["node_modules/" + package]
        version = pin["version"]
        if not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+", version) or packages[""]["dependencies"][package] != version:
            raise ValueError(f"Expected an exact stable {package} version")
        url = f"https://registry.npmjs.org/{package}/-/{package}-{version}.tgz"
        if pin["resolved"] != url:
            raise ValueError(f"Unexpected {package} source")
        data = fetch(url)
        if pin["integrity"] != "sha512-" + base64.b64encode(hashlib.sha512(data).digest()).decode():
            raise ValueError(f"{package} integrity mismatch")
        with tarfile.open(fileobj=io.BytesIO(data), mode="r:gz") as archive:
            for src, dest in [(f"dist/{stem}.min.js", f"{stem}.min.js"), ("LICENSE", f"{stem}.LICENSE")]:
                member = archive.getmember("package/" + src)
                if not member.isfile() or not 0 < member.size <= 4 * 1024 * 1024:
                    raise ValueError(f"Invalid {src}")
                result[str(LIB / dest)] = archive.extractfile(member).read()
    return result


def sync(repo, request=gh, fetch=download):
    owner = repo.split("/")[0]
    prs = json.loads(request("api", f"repos/{repo}/pulls?state=open&head={owner}:{BRANCH}&base=main"))
    if not prs:
        print("No open updater proposal")
        return
    pr, = prs
    head = pr["head"]
    if (pr["user"]["login"] != BOT or head["repo"]["full_name"] != repo or head["ref"] != BRANCH
            or pr["base"]["ref"] != "main" or pr["state"] != "open"):
        raise ValueError("Unexpected update proposal")
    sha = head["sha"]
    if not re.fullmatch("[0-9a-f]{40}", sha):
        raise ValueError("Invalid proposal revision")

    def read(path):
        return request("api", f"repos/{repo}/contents/{path}?ref={sha}",
                       "-H", "Accept: application/vnd.github.raw+json")

    lock = json.loads(read("package-lock.json"))
    current = json.loads(Path("package-lock.json").read_bytes())
    changed = any(lock["packages"]["node_modules/"+p] != current["packages"]["node_modules/"+p] for p in PACKAGES)
    if not changed:
        print("Embedded dependencies unchanged")
        return
    additions = [{"path": path, "contents": base64.b64encode(data).decode()}
                 for path, data in assets(lock, fetch).items() if data != read(path)]
    if additions:
        mutation = """mutation($input: CreateCommitOnBranchInput!) {
          createCommitOnBranch(input: $input) { commit { oid } }
        }"""
        payload = {"query": mutation, "variables": {"input": {
            "branch": {"repositoryNameWithOwner": repo, "branchName": BRANCH},
            "expectedHeadOid": sha,
            "message": {"headline": "chore(deps): refresh embedded browser libraries"},
            "fileChanges": {"additions": additions},
        }}}
        response = json.loads(request("api", "graphql", "--input", "-", payload=payload))
        sha = response["data"]["createCommitOnBranch"]["commit"]["oid"]
    # Commits made with GITHUB_TOKEN need an explicit CI dispatch. Retrying
    # after a failed dispatch must work even when the bytes already match.
    ref = json.loads(request("api", f"repos/{repo}/git/ref/heads/{BRANCH}"))
    if ref["object"]["sha"] != sha:
        raise ValueError("Update branch moved")
    request("workflow", "run", "ci.yml", "--repo", repo, "--ref", BRANCH)
    print("Requested full CI for", sha)


if __name__ == "__main__":
    sync(os.environ["GITHUB_REPOSITORY"])
