import base64
import hashlib
import io
import json
from pathlib import Path
import tarfile
import unittest

import vendor


class TestUpdate(unittest.TestCase):
    def setUp(self):
        self.pr = {"user": {"login":vendor.BOT}, "base":{"ref":"main"}, "state":"open",
                   "head":{"repo":{"full_name":"sample/recorder"}, "ref":"deps/upd", "sha":"a"*40}}
        self.lock = json.loads(Path("package-lock.json").read_bytes())
        self.calls = []
        self.archives = {}
        for package, stem in vendor.PACKAGES.items():
            stream = io.BytesIO()
            with tarfile.open(fileobj=stream, mode="w:gz") as archive:
                for name in ("LICENSE", f"dist/{stem}.min.js"):
                    info = tarfile.TarInfo("package/"+name)
                    info.size = 3
                    archive.addfile(info, io.BytesIO(b"new"))
            data = stream.getvalue()
            url = f"https://registry.npmjs.org/{package}/-/{package}-2.3.4.tgz"
            self.archives[url] = data
            self.lock["packages"][""]["dependencies"][package] = "2.3.4"
            self.lock["packages"]["node_modules/"+package] = {
                "version":"2.3.4","resolved":url,
                "integrity":"sha512-"+base64.b64encode(hashlib.sha512(data).digest()).decode()}

    def request(self, *args, payload=None):
        self.calls.append(args)
        if "/pulls?" in args[1]:
            return json.dumps([self.pr])
        if "package-lock.json?" in args[1]:
            return json.dumps(self.lock)
        if "/contents/" in args[1]:
            self.assertIn("?ref="+"a"*40, args[1])
            return b"new" if ".LICENSE?" in args[1] else b"old"
        if args[1] == "graphql":
            change = payload["variables"]["input"]
            self.assertEqual(change["expectedHeadOid"],"a"*40)
            self.assertEqual(change["branch"]["branchName"], "deps/upd")
            self.assertEqual({f["path"] for f in change["fileChanges"]["additions"]},
                             {"internal/api/static/lib/hls.min.js","internal/api/static/lib/htmx.min.js"})
            return json.dumps({"data":{"createCommitOnBranch":{"commit":{"oid":"b"*40}}}})
        if "/git/ref/" in args[1]:
            return json.dumps({"object":{"sha":"b"*40}})
        self.assertEqual(args, ("workflow","run","ci.yml","--repo","sample/recorder","--ref","deps/upd"))

    def run_sync(self):
        vendor.sync("sample/recorder",self.request,self.archives.__getitem__)

    def test_pins_assets_and_rechecks_updated_head(self):
        self.run_sync()
        self.assertEqual(self.calls[-1][0],"workflow")

    def test_rejects_another_author(self):
        self.pr["user"]["login"]="someone"
        with self.assertRaisesRegex(ValueError,"Unexpected update"):
            self.run_sync()
        self.assertEqual(len(self.calls),1)

    def test_rejects_unverified_bytes(self):
        self.lock["packages"]["node_modules/hls.js"]["integrity"]="sha512-bad"
        with self.assertRaisesRegex(ValueError,"integrity mismatch"):
            self.run_sync()
        self.assertEqual(len(self.calls),2)
