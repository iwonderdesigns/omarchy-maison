import importlib.machinery
import importlib.util
import io
import json
import os
import subprocess
import sys
import tarfile
import tempfile
import unittest
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path

sys.dont_write_bytecode = True
ROOT = Path(__file__).resolve().parent.parent
loader = importlib.machinery.SourceFileLoader("maison", os.environ.get("MAISON", str(ROOT / "maison")))
maison = importlib.util.module_from_spec(importlib.util.spec_from_loader("maison", loader))
loader.exec_module(maison)


class Case(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name).resolve()
        self.old, self.new = self.root / "old", self.root / "new"
        self.old.mkdir()
        self.new.mkdir()
        self.file = self.root / "setup.maison"

    def put(self, home, rel, text, mode=0o644):
        path = home / rel
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text)
        path.chmod(mode)
        return path

    def cli(self, *args):
        out = io.StringIO()
        with redirect_stdout(out), redirect_stderr(out):
            code = maison.main([str(a) for a in args])
        return code, out.getvalue()

    def save(self, *extra):
        return self.cli("save", self.file, "--home", self.old, "--yes", *extra)

    def load(self, *extra):
        return self.cli("load", self.file, "--home", self.new, "--yes", *extra)

    def craft(self, files, **manifest):
        base = {"format": 1, "home": "/home/x", "links": {}, "repos": {}, "gsettings": {}, "packages": [],
                "aur": [], "extensions": [], "files": {rel: {"mode": "644"} for rel in files}}
        maison.Bundle({**base, **manifest}, {k: v.encode() for k, v in files.items()}).write_file(self.file)


class RoundTrip(Case):
    def test_files_modes_and_links(self):
        self.put(self.old, ".config/hypr/a.lua", "one")
        self.put(self.old, ".config/omarchy/hooks/run", "#!/bin/sh\n", 0o755)
        (self.old / ".config/hypr/link").symlink_to("a.lua")
        self.assertEqual(self.save()[0], 0)
        self.assertEqual(self.load()[0], 0)
        self.assertEqual((self.new / ".config/hypr/a.lua").read_text(), "one")
        self.assertEqual((self.new / ".config/omarchy/hooks/run").stat().st_mode & 0o777, 0o755)
        self.assertEqual(os.readlink(self.new / ".config/hypr/link"), "a.lua")
        self.assertIn("Nothing to change", self.load()[1])

    def test_home_paths_are_rewritten(self):
        self.put(self.old, ".bashrc", f"PATH={self.old}/bin\nOTHER={self.old}er/bin\n")
        self.save()
        self.load()
        self.assertEqual((self.new / ".bashrc").read_text(), f"PATH={self.new}/bin\nOTHER={self.old}er/bin\n")

    def test_excluded_files_stay_out(self):
        self.put(self.old, ".config/hypr/a.lua", "one")
        self.put(self.old, ".config/hypr/a.lua.bak.123", "old")
        self.put(self.old, ".config/omarchy/cloud-credentials.json", "{}")
        self.save()
        self.assertEqual(list(maison.Bundle.read_file(self.file).contents), [".config/hypr/a.lua"])

    def test_custom_config(self):
        self.put(self.old, ".config/maison/maison.toml", 'include = ["notes"]')
        self.put(self.old, "notes/a", "one")
        self.put(self.old, ".bashrc", "two")
        self.save()
        self.assertEqual(list(maison.Bundle.read_file(self.file).contents), ["notes/a"])

    def test_config_command_never_overwrites(self):
        path = self.old / ".config/maison/maison.toml"
        self.cli("config", "--home", self.old)
        self.assertEqual(path.read_text(), (ROOT / "maison.default.toml").read_text())
        path.write_text("mine")
        self.cli("config", "--home", self.old)
        self.assertEqual(path.read_text(), "mine")

    def test_dry_run_changes_nothing(self):
        self.put(self.old, ".bashrc", "one")
        self.save()
        self.load("--dry-run")
        self.assertEqual(list(self.new.iterdir()), [])

    def test_undo(self):
        self.put(self.old, ".bashrc", "saved")
        self.put(self.old, ".profile", "added")
        self.put(self.new, ".bashrc", "mine", 0o600)
        self.save()
        self.load()
        self.assertEqual((self.new / ".bashrc").read_text(), "saved")
        self.assertEqual(self.cli("undo", "--home", self.new, "--yes")[0], 0)
        self.assertEqual((self.new / ".bashrc").read_text(), "mine")
        self.assertEqual((self.new / ".bashrc").stat().st_mode & 0o777, 0o600)
        self.assertFalse((self.new / ".profile").exists())
        self.assertIn("no load to undo", self.cli("undo", "--home", self.new, "--yes")[1])


class Hardware(Case):
    INPUT = ".config/hypr/input.lua"

    def setUp(self):
        super().setUp()
        self.put(self.old, self.INPUT, 'kb = "compose,altwin:swap_alt_win"')
        self.put(self.old, ".config/hypr/monitors.lua", "4k")
        self.save()

    def test_left_out_by_default(self):
        self.load()
        self.assertEqual((self.new / self.INPUT).read_text(), 'kb = "compose"')
        self.assertFalse((self.new / ".config/hypr/monitors.lua").exists())

    def test_included_on_request(self):
        self.load("--include-hardware")
        self.assertIn("swap_alt_win", (self.new / self.INPUT).read_text())
        self.assertTrue((self.new / ".config/hypr/monitors.lua").exists())

    def test_kept_when_this_machine_has_it(self):
        self.put(self.new, self.INPUT, 'old = "x,altwin:swap_alt_win"')
        self.load()
        self.assertIn("compose,altwin:swap_alt_win", (self.new / self.INPUT).read_text())


class Secrets(Case):
    def test_save_stops_without_showing_the_secret(self):
        secret = "ghp_" + "a1" * 20
        self.put(self.old, ".bashrc", f"export X={secret}")
        self.put(self.old, ".profile", "fine")
        code, out = self.save()
        self.assertEqual(code, 1)
        self.assertIn(".bashrc:1", out)
        self.assertNotIn(secret, out)
        self.assertFalse(self.file.exists())
        self.assertEqual(self.save("--skip-flagged")[0], 0)
        self.assertEqual(list(maison.Bundle.read_file(self.file).contents), [".profile"])


class Hostile(Case):
    def test_unsafe_paths_are_refused(self):
        for rel in ("../evil", "/etc/evil", "a/../../evil", ".ssh/authorized_keys", ".config/gh/hosts.yml"):
            with self.subTest(rel):
                self.craft({rel: "x"})
                self.assertEqual(self.load()[0], 1)
                self.assertEqual(list(self.new.iterdir()), [])

    def test_folder_linking_out_of_home_is_refused(self):
        outside = self.root / "outside"
        outside.mkdir()
        (self.new / "out").symlink_to(outside)
        self.craft({"out/evil": "x"})
        self.assertEqual(self.load()[0], 1)
        self.assertEqual(list(outside.iterdir()), [])

    def test_link_into_ssh_does_not_help(self):
        (self.new / ".ssh").mkdir()
        (self.new / "innocent").symlink_to(".ssh")
        self.craft({"innocent/authorized_keys": "x"})
        self.assertEqual(self.load()[0], 1)
        self.assertEqual(list((self.new / ".ssh").iterdir()), [])

    def test_bad_manifest_values_are_refused(self):
        for extra in ({"packages": ["--root=/"]}, {"extensions": ["--uninstall"]}, {"format": 99},
                      {"repos": {"a": {"url": "ext::sh -c id", "commit": "0" * 40}}},
                      {"repos": {"a": {"url": "https://x/y", "commit": "--hard"}}}):
            with self.subTest(extra):
                self.craft({"a.txt": "x"}, **extra)
                self.assertEqual(self.load()[0], 1)

    def test_not_a_maison_file(self):
        self.file.write_text("hello")
        self.assertIn("isn't a maison file", self.load()[1])
        with tarfile.open(self.file, "w:gz"):
            pass
        self.assertIn("isn't a saved setup", self.load()[1])


class Remote(Case):
    """The GitHub commands, against a stand-in gh and a local repository."""

    def setUp(self):
        super().setUp()
        self.hub = self.root / "hub"
        tools = self.root / "tools"
        tools.mkdir()
        self.visibility = self.root / "visibility"
        gh = tools / "gh"
        gh.write_text(f"""#!/bin/bash
case "$1 $2" in
  "repo view") [[ -f {self.visibility} ]] && cat {self.visibility} || {{ echo "Could not resolve to a Repository" >&2; exit 1; }} ;;
  "repo create") git init -q --bare -b main {self.hub}/$3.git; echo "${{4#--}}" >{self.visibility} ;;
esac
""")
        gh.chmod(0o755)
        changes = {"PATH": f"{tools}:{os.environ['PATH']}", "GIT_CONFIG_GLOBAL": str(self.root / "gitconfig")}
        old = {key: os.environ.get(key) for key in changes}
        os.environ.update(changes)
        self.addCleanup(lambda: [os.environ.pop(k) if v is None else os.environ.__setitem__(k, v)
                                 for k, v in old.items()])
        (self.root / "gitconfig").write_text(
            f'[user]\nname = Test\nemail = test@example.com\n[url "file://{self.hub}/"]\ninsteadOf = https://github.com/\n')
        self.put(self.old, ".bashrc", "one")

    def remote_save(self, *extra):
        return self.cli("remote", "save", "org/setup", "--home", self.old, "--yes", *extra)

    def test_save_twice_and_load(self):
        code, out = self.remote_save()
        self.assertEqual(code, 0, out)
        self.assertEqual(self.visibility.read_text().strip(), "private")
        self.assertIn("already up to date", self.remote_save()[1])
        self.put(self.old, ".profile", "two")
        (self.old / ".bashrc").unlink()
        self.assertEqual(self.remote_save()[0], 0)
        code, out = self.cli("remote", "load", "org/setup", "--home", self.new, "--yes")
        self.assertEqual(code, 0, out)
        self.assertEqual((self.new / ".profile").read_text(), "two")
        self.assertFalse((self.new / ".bashrc").exists())

    def test_public_repo_is_refused(self):
        self.remote_save()
        self.visibility.write_text("PUBLIC")
        self.put(self.old, ".bashrc", "changed")
        self.assertIn("is public", self.remote_save()[1])
        self.assertEqual(self.remote_save("--public")[0], 0)

    def test_repo_with_other_contents_is_refused(self):
        work = self.root / "work"
        run = lambda *a: subprocess.run(a, check=True, capture_output=True)
        run("git", "init", "-q", "--bare", "-b", "main", self.hub / "org/setup.git")
        run("git", "clone", "-q", self.hub / "org/setup.git", work)
        (work / "code.py").write_text("x")
        run("git", "-C", work, "add", "-A")
        run("git", "-C", work, "commit", "-qm", "x")
        run("git", "-C", work, "push", "-q", "origin", "HEAD:main")
        self.visibility.write_text("PRIVATE")
        self.assertIn("already holds something else", self.remote_save()[1])

    def test_bad_repo_name(self):
        for name in ("setup", "org/setup/more", "--org/x", "https://github.com/org/x"):
            self.assertRaises(maison.Failure, maison.check_remote, name)


if __name__ == "__main__":
    unittest.main()
