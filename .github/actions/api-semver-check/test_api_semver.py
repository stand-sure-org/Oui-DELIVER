"""Tests for api-semver.py: each case builds a throwaway git repo with a tagged release. Run: python3 -m unittest."""
import os
import pathlib
import subprocess
import sys
import tempfile
import unittest

# Isolated from the developer's git config (signing, hooks).
ENV = {**os.environ, "GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_NOSYSTEM": "1"}
SCRIPT = pathlib.Path(__file__).with_name("api-semver.py").resolve()
API = "src/Lib/PublicAPI.{}.txt"
RULES = "src/Lib.Analyzers/AnalyzerReleases.{}.md"
RULES_HEADER = "; Unshipped analyzer release\n"
NEW_RULE = "\n### New Rules\n\nRule ID | Category | Severity | Notes\n--------|----------|----------|-------\nX1001 | Usage | Warning | A\n"


class ApiSemverTests(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.TemporaryDirectory()
        self.root = pathlib.Path(self.dir.name)
        self.git("init", "-q")
        self.write(API.format("Shipped"), "#nullable enable\nLib.A\nLib.A.Run() -> void\n")
        self.write(API.format("Unshipped"), "#nullable enable\n")
        self.write(RULES.format("Shipped"), "; Shipped analyzer releases\n")
        self.write(RULES.format("Unshipped"), RULES_HEADER)
        self.commit_and_tag("1.0.0")

    def tearDown(self):
        self.dir.cleanup()

    def git(self, *args):
        subprocess.run(["git", "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false", *args],
                       cwd=self.root, check=True, capture_output=True, env=ENV)

    def write(self, path, text):
        file = self.root / path
        file.parent.mkdir(parents=True, exist_ok=True)
        file.write_text(text)

    def commit_and_tag(self, tag=None):
        self.git("add", "-A")
        self.git("commit", "-q", "-m", "c", "--allow-empty", "--no-verify")
        if tag:
            self.git("tag", tag)

    def run_script(self, *args):
        result = subprocess.run([sys.executable, str(SCRIPT), *args], cwd=self.root, capture_output=True, text=True, env=ENV)
        return result.returncode, result.stdout

    def level(self):
        return self.run_script("required")[1].split()[0]

    def test_no_change_is_patch(self):
        self.assertEqual(self.level(), "patch")
        self.assertEqual(self.run_script("check")[0], 0)

    def test_added_api_is_minor_and_a_patch_version_fails(self):
        self.write(API.format("Unshipped"), "#nullable enable\nLib.A.Stop() -> void\n")
        self.assertEqual(self.level(), "minor")
        self.assertEqual(self.run_script("check")[0], 1)
        self.assertEqual(self.run_script("check", "--version", "1.1.0")[0], 0)
        self.assertEqual(self.run_script("check", "--warn")[0], 0)

    def test_new_rule_is_minor(self):
        self.write(RULES.format("Unshipped"), RULES_HEADER + NEW_RULE)
        self.assertEqual(self.level(), "minor")

    def test_removed_api_is_major(self):
        self.write(API.format("Unshipped"), "#nullable enable\n*REMOVED*Lib.A.Run() -> void\n")
        self.assertEqual(self.level(), "major")
        self.assertEqual(self.run_script("check", "--version", "1.1.0")[0], 1)
        self.assertEqual(self.run_script("check", "--version", "2.0.0")[0], 0)

    def test_edited_shipped_line_is_major(self):
        self.write(API.format("Shipped"), "#nullable enable\nLib.A\nLib.A.Run(int n) -> void\n")
        self.assertEqual(self.level(), "major")

    def test_below_one_a_break_needs_only_minor(self):
        self.git("tag", "-d", "1.0.0")
        self.git("tag", "0.3.0")
        self.write(API.format("Unshipped"), "#nullable enable\n*REMOVED*Lib.A.Run() -> void\n")
        self.assertEqual(self.run_script("check", "--version", "0.4.0")[0], 0)

    def test_first_release_without_a_tag(self):
        self.git("tag", "-d", "1.0.0")
        out = self.run_script("required")[1]
        self.assertTrue(out.startswith("minor (since the start)"), out)
        self.assertEqual(self.run_script("check", "--release", "--version", "0.1.0")[0], 0)
        self.assertEqual(self.run_script("ship")[0], 0)
        self.assertEqual((self.root / "NEXT_VERSION").read_text(), "0.1.0\n")

    def test_more_than_required_passes(self):
        self.assertEqual(self.run_script("check", "--version", "2.0.0")[0], 0)

    def test_next_version_file_is_the_default(self):
        self.write(API.format("Unshipped"), "#nullable enable\nLib.A.Stop() -> void\n")
        self.write("NEXT_VERSION", "1.1.0\n")
        self.assertEqual(self.run_script("check")[0], 0)

    def test_release_fails_with_unshipped_left(self):
        self.write(API.format("Unshipped"), "#nullable enable\nLib.A.Stop() -> void\n")
        code, out = self.run_script("check", "--release", "--version", "1.1.0")
        self.assertEqual(code, 1)
        self.assertIn("unshipped entries left", out)

    def test_release_tag_compares_with_the_previous_tag(self):
        self.write(API.format("Shipped"), "#nullable enable\nLib.A\nLib.A.Run() -> void\nLib.A.Stop() -> void\n")
        self.commit_and_tag("1.0.1")
        args = ("--exclude-tag", "1.0.1", "check", "--release", "--version", "1.0.1")
        self.assertEqual(self.run_script(*args)[0], 1)

    def test_ship_moves_entries_and_writes_the_version(self):
        self.write(API.format("Unshipped"), "#nullable enable\nLib.A.Stop() -> void\n*REMOVED*Lib.A.Run() -> void\n")
        self.write(RULES.format("Unshipped"), RULES_HEADER + NEW_RULE)
        self.write("src/Lib/Lib.csproj", "<Project><PropertyGroup><VersionPrefix>1.0.0</VersionPrefix></PropertyGroup></Project>")
        self.assertEqual(self.run_script("ship")[0], 0)
        self.assertEqual((self.root / API.format("Shipped")).read_text(), "#nullable enable\nLib.A\nLib.A.Stop() -> void\n")
        self.assertEqual((self.root / API.format("Unshipped")).read_text(), "#nullable enable\n")
        self.assertIn("## Release 2.0.0\n\n### New Rules", (self.root / RULES.format("Shipped")).read_text())
        self.assertEqual((self.root / RULES.format("Unshipped")).read_text(), RULES_HEADER)
        self.assertEqual((self.root / "NEXT_VERSION").read_text(), "2.0.0\n")
        self.assertIn("<VersionPrefix>2.0.0</VersionPrefix>", (self.root / "src/Lib/Lib.csproj").read_text())
        self.assertEqual(self.run_script("check", "--release")[0], 0)


if __name__ == "__main__":
    unittest.main()
