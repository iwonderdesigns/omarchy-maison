package maison

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// world is two home folders, a file to save to, and an environment of its own.
type world struct {
	*testing.T
	root, old, new, file string
	env                  []string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &world{T: t, root: root, old: root + "/old", new: root + "/new", file: root + "/setup.maison"}
	for _, folder := range []string{w.old, w.new, root + "/home"} {
		if err := os.Mkdir(folder, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w.env = []string{"HOME=" + root + "/home", "PATH=" + os.Getenv("PATH")}
	return w
}

func (w *world) put(path, text string, mode os.FileMode) {
	w.Helper()
	if err := writeBytes(path, []byte(text), mode); err != nil {
		w.Fatal(err)
	}
}

func (w *world) read(path string) string {
	w.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		w.Fatal(err)
	}
	return string(data)
}

func (w *world) equal(got, want any) {
	w.Helper()
	if got != want {
		w.Fatalf("got %q, want %q", got, want)
	}
}

func (w *world) contains(text, part string) {
	w.Helper()
	if !strings.Contains(text, part) {
		w.Fatalf("%q is missing from:\n%s", part, text)
	}
}

func (w *world) absent(path string) {
	w.Helper()
	if _, err := os.Lstat(path); err == nil {
		w.Fatalf("%s exists", path)
	}
}

func (w *world) untouched(folder string) {
	w.Helper()
	if entries, _ := os.ReadDir(folder); len(entries) > 0 {
		w.Fatalf("%s has %v in it", folder, entries)
	}
}

func (w *world) typed(input string, args ...string) (int, string) {
	var out bytes.Buffer
	app := &App{In: strings.NewReader(input), Out: &out, Err: &out, Env: w.env}
	return app.Run(args), out.String()
}

func (w *world) cli(args ...string) (int, string) { return w.typed("", args...) }

func (w *world) must(args ...string) string {
	w.Helper()
	code, out := w.cli(args...)
	if code != 0 {
		w.Fatalf("maison %v: exit %d\n%s", args, code, out)
	}
	return out
}

func (w *world) refused(want string, args ...string) {
	w.Helper()
	code, out := w.cli(args...)
	if code == 0 {
		w.Fatalf("maison %v succeeded:\n%s", args, out)
	}
	w.contains(out, want)
}

func (w *world) save(extra ...string) string {
	w.Helper()
	return w.must(append([]string{"save", w.file, "--home", w.old, "--yes"}, extra...)...)
}

func (w *world) loadArgs(extra ...string) []string {
	return append([]string{"load", w.file, "--home", w.new, "--yes"}, extra...)
}

func (w *world) load(extra ...string) string { w.Helper(); return w.must(w.loadArgs(extra...)...) }

func (w *world) saved() []string {
	w.Helper()
	b, err := readBundleFile(w.file)
	if err != nil {
		w.Fatal(err)
	}
	return sortedKeys(b.contents)
}

// craft writes a saved setup by hand, to hold what save never would.
func (w *world) craft(files map[string]string, change func(*manifest)) {
	w.Helper()
	b := &bundle{contents: map[string][]byte{}, manifest: manifest{Format: 1, Home: "/home/x",
		Files: map[string]fileInfo{}, Links: map[string]string{}, Repos: map[string]repository{},
		GSettings: map[string]string{}, Packages: []string{}, AUR: []string{}, Extensions: []string{}}}
	for rel, text := range files {
		b.contents[rel] = []byte(text)
		b.manifest.Files[rel] = fileInfo{"644"}
	}
	if change != nil {
		change(&b.manifest)
	}
	if err := b.writeFile(w.file); err != nil {
		w.Fatal(err)
	}
}

func TestFilesModesAndLinks(t *testing.T) {
	w := newWorld(t)
	w.put(w.old+"/.config/hypr/a.lua", "one", 0o644)
	w.put(w.old+"/.config/omarchy/hooks/run", "#!/bin/sh\n", 0o755)
	if err := os.Symlink("a.lua", w.old+"/.config/hypr/link"); err != nil {
		t.Fatal(err)
	}
	w.save()
	w.load()
	w.equal(w.read(w.new+"/.config/hypr/a.lua"), "one")
	info, _ := os.Stat(w.new + "/.config/omarchy/hooks/run")
	w.equal(info.Mode().Perm(), os.FileMode(0o755))
	link, _ := os.Readlink(w.new + "/.config/hypr/link")
	w.equal(link, "a.lua")
	w.contains(w.load(), "Nothing to change")
	info, _ = os.Stat(w.file)
	w.equal(info.Mode().Perm(), os.FileMode(0o600))
}

func TestHomePathsAreRewritten(t *testing.T) {
	w := newWorld(t)
	w.put(w.old+"/.bashrc", "A="+w.old+"/bin\nB="+w.old+"er/bin\nC="+w.old, 0o644)
	w.save()
	w.load()
	w.equal(w.read(w.new+"/.bashrc"), "A="+w.new+"/bin\nB="+w.old+"er/bin\nC="+w.new)
}

func TestExcludedFilesStayOut(t *testing.T) {
	w := newWorld(t)
	for _, rel := range []string{"hypr/a.lua", "hypr/a.lua.bak.123", "omarchy/cloud-credentials.json", "git/id_rsa"} {
		w.put(w.old+"/.config/"+rel, "x", 0o644)
	}
	w.save()
	w.equal(strings.Join(w.saved(), " "), ".config/hypr/a.lua")
}

func TestCustomConfig(t *testing.T) {
	w := newWorld(t)
	w.put(w.old+"/.config/maison/maison.toml", `include = ["notes", "*.txt"]`, 0o644)
	w.put(w.old+"/notes/a", "one", 0o644)
	w.put(w.old+"/b.txt", "one", 0o644)
	w.put(w.old+"/.bashrc", "two", 0o644)
	w.save()
	w.equal(strings.Join(w.saved(), " "), "b.txt notes/a")
	w.put(w.old+"/.config/maison/maison.toml", `include = ["../old"]`, 0o644)
	w.refused("isn't a path inside your home", "save", w.file, "--home", w.old, "--yes")
}

func TestConfigNeverOverwrites(t *testing.T) {
	w := newWorld(t)
	path := w.old + "/.config/maison/maison.toml"
	w.must("config", "--home", w.old)
	w.equal(w.read(path), defaultConfig)
	w.put(path, "mine", 0o644)
	w.must("config", "--home", w.old)
	w.equal(w.read(path), "mine")
}

func TestDryRunChangesNothing(t *testing.T) {
	w := newWorld(t)
	w.put(w.old+"/.bashrc", "one", 0o644)
	w.save()
	w.contains(w.load("--dry-run"), "~/.bashrc")
	w.untouched(w.new)
}

func TestAsksFirst(t *testing.T) {
	w := newWorld(t)
	w.put(w.old+"/.bashrc", "one", 0o644)
	w.save()
	for input, want := range map[string]string{"n\n": "nothing was changed", "\n": "nothing was changed", "": "needs a yes or no"} {
		code, out := w.typed(input, "load", w.file, "--home", w.new)
		w.equal(code, 1)
		w.contains(out, want)
		w.untouched(w.new)
	}
	code, _ := w.typed("n\n", "save", w.file, "--home", w.old)
	w.equal(code, 1)
	code, _ = w.typed("y\n", "load", "--home", w.new, w.file)
	w.equal(code, 0)
	w.equal(w.read(w.new+"/.bashrc"), "one")
}

func TestDiff(t *testing.T) {
	w := newWorld(t)
	w.put(w.old+"/.bashrc", "saved\n", 0o644)
	w.put(w.new+"/.bashrc", "mine\n", 0o644)
	w.save()
	out := w.load("--diff", "--dry-run")
	w.contains(out, "-mine")
	w.contains(out, "+saved")
}

func TestUndo(t *testing.T) {
	w := newWorld(t)
	w.put(w.old+"/.bashrc", "saved", 0o644)
	w.put(w.old+"/.profile", "added", 0o644)
	w.put(w.new+"/elsewhere", "original", 0o600)
	w.put(w.old+"/.XCompose", "saved", 0o644)
	w.put(w.new+"/.bashrc", "mine", 0o600)
	if err := os.Symlink("elsewhere", w.new+"/.XCompose"); err != nil {
		t.Fatal(err)
	}
	w.save()
	w.load()
	w.equal(w.read(w.new+"/.bashrc"), "saved")
	w.equal(w.read(w.new+"/elsewhere"), "original")
	w.put(w.old+"/.bashrc", "second", 0o644)
	w.save()
	w.load()
	w.must("undo", "--home", w.new, "--yes")
	w.equal(w.read(w.new+"/.bashrc"), "saved")
	w.must("undo", "--home", w.new, "--yes")
	w.equal(w.read(w.new+"/.bashrc"), "mine")
	info, _ := os.Stat(w.new + "/.bashrc")
	w.equal(info.Mode().Perm(), os.FileMode(0o600))
	link, _ := os.Readlink(w.new + "/.XCompose")
	w.equal(link, "elsewhere")
	w.absent(w.new + "/.profile")
	w.refused("no load to undo", "undo", "--home", w.new, "--yes")
}

func TestHardware(t *testing.T) {
	const input, monitors = "/.config/hypr/input.lua", "/.config/hypr/monitors.lua"
	setup := func(t *testing.T) *world {
		w := newWorld(t)
		w.put(w.old+input, `kb = "compose,altwin:swap_alt_win"`, 0o644)
		w.put(w.old+monitors, "4k", 0o644)
		w.save()
		return w
	}
	t.Run("left out by default", func(t *testing.T) {
		w := setup(t)
		w.load()
		w.equal(w.read(w.new+input), `kb = "compose"`)
		w.absent(w.new + monitors)
	})
	t.Run("included on request", func(t *testing.T) {
		w := setup(t)
		w.load("--include-hardware")
		w.contains(w.read(w.new+input), "swap_alt_win")
		w.equal(w.read(w.new+monitors), "4k")
	})
	t.Run("kept when this machine has it", func(t *testing.T) {
		w := setup(t)
		w.put(w.new+input, `old = "x,altwin:swap_alt_win"`, 0o644)
		w.load()
		w.equal(w.read(w.new+input), `kb = "compose,altwin:swap_alt_win"`)
	})
}

func TestSecretsStopTheSave(t *testing.T) {
	w := newWorld(t)
	token := "ghp_" + strings.Repeat("a1", 20)
	w.put(w.old+"/.bashrc", "# hi\nexport X="+token, 0o644)
	w.put(w.old+"/.profile", "fine", 0o644)
	code, out := w.cli("save", w.file, "--home", w.old, "--yes")
	w.equal(code, 1)
	w.contains(out, ".bashrc:2")
	if strings.Contains(out, token) {
		t.Fatal("the secret was printed")
	}
	w.absent(w.file)
	w.save("--skip-flagged")
	w.equal(strings.Join(w.saved(), " "), ".profile")
}

func TestSecretPatterns(t *testing.T) {
	for line, want := range map[string]bool{
		`"api_key": "abcdefgh12345678xyz"`:         true,
		`PASSWORD=hunter2hunter2hunter2`:           true,
		`url = https://ann:s3cretpass@example.com`: true,
		`-----BEGIN OPENSSH PRIVATE KEY-----`:      true,
		`token_file = some_long_name_without_any`:  false,
		`password = $(op read op://x/y)`:           false,
		`https://example.com/a:b`:                  false,
	} {
		b := &bundle{contents: map[string][]byte{"f": []byte(line)}}
		if got := len(findSecrets(b, nil)) > 0; got != want {
			t.Errorf("%s: flagged %v, want %v", line, got, want)
		}
	}
}

func TestUnsafePathsAreRefused(t *testing.T) {
	for _, rel := range []string{"../evil", "/etc/evil", "a/../../evil", "a//b", ".", ".ssh/authorized_keys", ".config/gh/hosts.yml"} {
		t.Run(rel, func(t *testing.T) {
			w := newWorld(t)
			w.craft(map[string]string{rel: "x"}, nil)
			w.refused("refusing", w.loadArgs()...)
			w.untouched(w.new)
			w.craft(nil, func(m *manifest) { m.Links[rel] = "x" })
			w.refused("refusing", w.loadArgs()...)
			w.untouched(w.new)
		})
	}
}

func TestLinkedFoldersCantLeadAway(t *testing.T) {
	for _, target := range []string{"outside", "missing", "new/.ssh"} {
		t.Run(target, func(t *testing.T) {
			w := newWorld(t)
			for _, folder := range []string{"/outside", "/new/.ssh"} {
				if err := os.Mkdir(w.root+folder, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(filepath.Join(w.root, target), w.new+"/innocent"); err != nil {
				t.Fatal(err)
			}
			w.craft(map[string]string{"innocent/authorized_keys": "x"}, nil)
			w.refused("nothing was changed", w.loadArgs()...)
			w.untouched(w.root + "/outside")
			w.untouched(w.new + "/.ssh")
			w.absent(w.root + "/missing")
		})
	}
}

func TestBadDescriptionsAreRefused(t *testing.T) {
	commit := strings.Repeat("0", 40)
	for name, change := range map[string]func(*manifest){
		"package":   func(m *manifest) { m.Packages = []string{"--root=/"} },
		"aur":       func(m *manifest) { m.AUR = []string{"a b"} },
		"extension": func(m *manifest) { m.Extensions = []string{"--uninstall"} },
		"format":    func(m *manifest) { m.Format = 99 },
		"url":       func(m *manifest) { m.Repos["a"] = repository{commit, "ext::sh -c id"} },
		"commit":    func(m *manifest) { m.Repos["a"] = repository{"--hard", "https://x/y"} },
		"mode":      func(m *manifest) { m.Files["a.txt"] = fileInfo{"rwx"} },
		"missing":   func(m *manifest) { m.Files["b.txt"] = fileInfo{"644"} },
		"home":      func(m *manifest) { m.Home = "" },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.craft(map[string]string{"a.txt": "x"}, change)
			w.refused("setup.maison", w.loadArgs()...)
			w.untouched(w.new)
		})
	}
}

func TestNotASavedSetup(t *testing.T) {
	w := newWorld(t)
	w.refused("doesn't exist", w.loadArgs()...)
	w.put(w.file, "hello", 0o644)
	w.refused("isn't a maison file", w.loadArgs()...)
}

func TestUsage(t *testing.T) {
	w := newWorld(t)
	for _, args := range [][]string{{}, {"nope"}, {"save"}, {"save", "a", "b"}, {"load", "a", "--nope"}, {"remote"}, {"undo", "x"}} {
		code, _ := w.cli(args...)
		w.equal(code, 2)
	}
	for _, args := range [][]string{{"--help"}, {"--version"}, {"save", "--help"}, {"remote", "save", "-h"}, {"remote", "--help"}} {
		w.must(args...)
	}
}

func (w *world) sh(name string, args ...string) {
	w.Helper()
	cmd := exec.Command(name, args...)
	cmd.Env = w.env
	if out, err := cmd.CombinedOutput(); err != nil {
		w.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
}

// withHub puts a stand-in gh on the path, and sends github.com to a folder.
func withHub(t *testing.T) (w *world, visibility string) {
	w = newWorld(t)
	visibility = w.root + "/visibility"
	w.put(w.root+"/tools/gh", `#!/bin/bash
case "$1 $2" in
  "repo view") [[ -f `+visibility+` ]] && cat `+visibility+` || { echo "Could not resolve to a Repository" >&2; exit 1; } ;;
  "repo create") git init -q --bare -b main `+w.root+`/hub/$3.git; echo "${4#--}" >`+visibility+` ;;
esac
`, 0o755)
	w.put(w.root+"/gitconfig", "[user]\nname = Test\nemail = test@example.com\n[url \"file://"+w.root+
		"/hub/\"]\ninsteadOf = https://github.com/\n", 0o644)
	w.env = []string{"HOME=" + w.root + "/home", "PATH=" + w.root + "/tools:" + os.Getenv("PATH"),
		"GIT_CONFIG_GLOBAL=" + w.root + "/gitconfig", "GIT_CONFIG_NOSYSTEM=1"}
	w.put(w.old+"/.bashrc", "one", 0o644)
	return w, visibility
}

func TestRemoteSaveAndLoad(t *testing.T) {
	w, visibility := withHub(t)
	save := []string{"remote", "save", "org/setup", "--home", w.old, "--yes"}
	w.must(save...)
	w.equal(strings.TrimSpace(w.read(visibility)), "private")
	w.contains(w.must(save...), "already up to date")
	w.put(w.old+"/.profile", "two", 0o644)
	os.Remove(w.old + "/.bashrc")
	w.must(save...)
	w.must("remote", "load", "org/setup", "--home", w.new, "--yes")
	w.equal(w.read(w.new+"/.profile"), "two")
	w.absent(w.new + "/.bashrc")

	w.put(visibility, "PUBLIC", 0o644)
	w.put(w.old+"/.profile", "three", 0o644)
	w.refused("is public", save...)
	w.must(append(save, "--public", "-m", "On purpose")...)
}

func TestRemoteWithOtherContentsIsRefused(t *testing.T) {
	w, visibility := withHub(t)
	hub, work := w.root+"/hub/org/setup.git", w.root+"/work"
	w.sh("git", "init", "-q", "--bare", "-b", "main", hub)
	w.sh("git", "clone", "-q", hub, work)
	w.put(work+"/code.go", "x", 0o644)
	w.sh("git", "-C", work, "add", "-A")
	w.sh("git", "-C", work, "commit", "-qm", "x")
	w.sh("git", "-C", work, "push", "-q", "origin", "HEAD:main")
	w.put(visibility, "PRIVATE", 0o644)
	w.refused("already holds something else", "remote", "save", "org/setup", "--home", w.old, "--yes")
	for _, name := range []string{"setup", "org/setup/more", "https://github.com/org/x"} {
		w.refused("isn't a GitHub repo", "remote", "save", name, "--home", w.old)
	}
}

func TestPluginRepos(t *testing.T) {
	w, _ := withHub(t)
	const plugins = "/.config/omarchy/plugins/"
	hub, seed := w.root+"/hub/org/plugin.git", w.root+"/seed"
	w.sh("git", "init", "-q", "--bare", "-b", "main", hub)
	w.sh("git", "clone", "-q", hub, seed)
	w.put(seed+"/main.qml", "one", 0o644)
	w.sh("git", "-C", seed, "add", "-A")
	w.sh("git", "-C", seed, "commit", "-qm", "one")
	w.sh("git", "-C", seed, "push", "-q", "origin", "HEAD:main")
	for _, name := range []string{"clean", "edited"} {
		w.sh("git", "clone", "-q", "https://github.com/org/plugin.git", w.old+plugins+name)
	}
	w.put(w.old+plugins+"edited/main.qml", "mine", 0o644)
	// A later commit must not replace the saved one.
	w.put(seed+"/main.qml", "two", 0o644)
	w.sh("git", "-C", seed, "commit", "-qam", "two")
	w.sh("git", "-C", seed, "push", "-q", "origin", "HEAD:main")

	w.save()
	if files := w.saved(); slices.Contains(files, plugins[1:]+"clean/main.qml") || !slices.Contains(files, plugins[1:]+"edited/main.qml") {
		t.Fatalf("saved %v", files)
	}
	w.load()
	w.equal(w.read(w.new+plugins+"clean/main.qml"), "one")
	w.equal(w.read(w.new+plugins+"edited/main.qml"), "mine")
}
