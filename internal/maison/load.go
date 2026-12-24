package maison

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// plan is what loading a setup would change on this machine.
type plan struct {
	m                         *machine
	b                         *bundle
	data                      map[string][]byte
	created, changed, skipped []string
	same                      int
	links                     map[string]string
	repos                     map[string]repository
	packages, aur, extensions []string
	unavailable               []string
	settings                  map[string]string
	theme                     string
}

func newPlan(m *machine, b *bundle, o options) (*plan, error) {
	p := &plan{m: m, b: b, data: map[string][]byte{}, links: map[string]string{}, repos: map[string]repository{},
		settings: map[string]string{}}
	hw := b.manifest.Hardware

	for _, rel := range sortedKeys(b.contents) {
		if !o.includeHardware && matches(rel, hw.Files) {
			p.skipped = append(p.skipped, rel)
			continue
		}
		info, statErr := os.Lstat(m.path(rel))
		var current []byte
		if statErr == nil && !info.IsDir() {
			data, err := os.ReadFile(m.path(rel))
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
			current = data
		}
		data := p.adapt(b.contents[rel])
		if !o.includeHardware {
			for _, rule := range hw.Text {
				if rule.File == rel && rule.Text != "" && !bytes.Contains(current, []byte(rule.Text)) {
					data = bytes.ReplaceAll(data, []byte(rule.Text), nil)
				}
			}
		}
		p.data[rel] = data
		mode, _ := parseMode(b.manifest.Files[rel].Mode)
		switch {
		case statErr != nil:
			p.created = append(p.created, rel)
		case !info.Mode().IsRegular() || info.Mode().Perm() != mode || !bytes.Equal(current, data):
			p.changed = append(p.changed, rel)
		default:
			p.same++
		}
	}

	for _, rel := range sortedKeys(b.manifest.Links) {
		target := string(p.adapt([]byte(b.manifest.Links[rel])))
		if info, err := os.Lstat(m.path(rel)); err == nil && info.IsDir() {
			m.app.warn("~/%s is a folder here and a link in the saved setup; leaving it alone", rel)
			continue
		}
		if now, err := os.Readlink(m.path(rel)); err != nil || now != target {
			p.links[rel] = target
		}
	}
	for rel, repo := range b.manifest.Repos {
		if _, err := os.Lstat(m.path(rel)); err != nil {
			p.repos[rel] = repo
		}
	}

	if m.live {
		if !o.noPackages {
			p.planPackages(o.includeHardware)
		}
		now := m.gsettings(sortedKeys(b.manifest.GSettings))
		for name, value := range b.manifest.GSettings {
			if current, ok := now[name]; ok && current != value {
				p.settings[name] = value
			}
		}
		if b.manifest.Theme != m.theme() {
			p.theme = b.manifest.Theme
		}
	}
	return p, nil
}

func (p *plan) planPackages(includeHardware bool) {
	set := func(names []string) map[string]bool {
		found := map[string]bool{}
		for _, name := range names {
			found[strings.ToLower(name)] = true
		}
		return found
	}
	app, m := p.m.app, p.b.manifest
	installed, available := set(app.words("pacman", "-Qq")), set(app.words("pacman", "-Slq"))
	wanted := func(names []string) []string {
		return slices.DeleteFunc(slices.Clone(names), func(name string) bool {
			return installed[strings.ToLower(name)] || (!includeHardware && matches(name, m.Hardware.Packages))
		})
	}
	for _, name := range wanted(m.Packages) {
		if available[strings.ToLower(name)] {
			p.packages = append(p.packages, name)
		} else {
			p.unavailable = append(p.unavailable, name)
		}
	}
	p.aur = wanted(m.AUR)
	if app.lookPath("code") != "" || slices.Contains(p.packages, "visual-studio-code-bin") {
		have := set(app.words("code", "--list-extensions"))
		for _, name := range m.Extensions {
			if !have[strings.ToLower(name)] {
				p.extensions = append(p.extensions, name)
			}
		}
	}
}

// adapt points paths in text at this machine's home folder.
func (p *plan) adapt(data []byte) []byte {
	old, now := []byte(p.b.manifest.Home), []byte(p.m.home)
	if bytes.Equal(old, now) || !utf8.Valid(data) {
		return data
	}
	var out []byte
	for {
		i := bytes.Index(data, old)
		if i < 0 {
			return append(out, data...)
		}
		out, data = append(out, data[:i]...), data[i+len(old):]
		// /home/ann is not the start of /home/anna.
		if len(data) > 0 && (data[0] == '_' || data[0] == '.' || data[0] == '-' || data[0] >= utf8.RuneSelf ||
			'0' <= data[0] && data[0] <= '9' || 'A' <= data[0] && data[0] <= 'Z' || 'a' <= data[0] && data[0] <= 'z') {
			out = append(out, old...)
		} else {
			out = append(out, now...)
		}
	}
}

func (p *plan) empty() bool {
	return len(p.created)+len(p.changed)+len(p.links)+len(p.repos)+len(p.packages)+len(p.aur)+
		len(p.extensions)+len(p.settings) == 0 && p.theme == ""
}

func (p *plan) files() []string { return slices.Concat(p.created, p.changed) }

func (p *plan) show(diff bool) {
	app := p.m.app
	listing := func(title string, names []string) {
		if len(names) > 0 {
			app.say("\n%s (%d):", title, len(names))
			for _, name := range names {
				app.say("  %s", name)
			}
		}
	}
	each := func(names []string, line func(string) string) []string {
		lines := make([]string, len(names))
		for i, name := range names {
			lines[i] = line(name)
		}
		return lines
	}
	home := func(rel string) string { return "~/" + rel }

	listing("New files", each(p.created, home))
	listing("Files to replace", each(p.changed, home))
	if diff {
		for _, rel := range p.changed {
			if utf8.Valid(p.data[rel]) {
				r := app.runIn(command{stdin: p.data[rel]}, "diff", "-u", "--label", "~/"+rel+" (now)",
					"--label", "~/"+rel+" (saved)", "--", p.m.path(rel), "-")
				app.say("\n%s", strings.TrimRight(r.out+r.err, "\n"))
			}
		}
	}
	listing("Links", each(sortedKeys(p.links), func(rel string) string { return "~/" + rel + " -> " + p.links[rel] }))
	listing("Download from Git", each(sortedKeys(p.repos), func(rel string) string {
		return "~/" + rel + "  from " + p.repos[rel].URL
	}))
	listing("Install packages", p.packages)
	listing("Install from the AUR", p.aur)
	listing("Install VS Code extensions", p.extensions)
	listing("Packages not found in this machine's repositories, skipped", p.unavailable)
	listing("Desktop settings", each(sortedKeys(p.settings), func(name string) string { return name + " = " + p.settings[name] }))
	if p.theme != "" {
		app.say("\nTheme: %s", p.theme)
	}
	listing("Tied to the other machine's hardware, skipped (--include-hardware loads them)", each(p.skipped, home))
	app.say("\n%d files are already the same.", p.same)

	var code []string
	for _, rel := range p.files() {
		if runsCode(rel, p.data[rel]) {
			code = append(code, rel)
		}
	}
	if len(code)+len(p.repos)+len(p.packages)+len(p.aur)+len(p.extensions) > 0 {
		app.say("\nThis setup can run code on your computer. Only load one from someone you trust.")
		listing("Files that run code", each(code, home))
	}
}

func runsCode(rel string, data []byte) bool {
	return bytes.HasPrefix(data, []byte("#!")) ||
		slices.Contains([]string{".lua", ".qml", ".js", ".sh", ".desktop", ".service"}, path.Ext(rel)) ||
		slices.Contains([]string{".bashrc", ".bash_profile", ".profile"}, rel) ||
		strings.Contains(rel, "/hooks/") || strings.Contains(rel, "/uwsm/")
}

// resolve follows links in a folder's path, including one not made yet.
func resolve(folder string) (string, error) {
	if _, err := os.Lstat(folder); errors.Is(err, fs.ErrNotExist) {
		parent, err := resolve(filepath.Dir(folder))
		return filepath.Join(parent, filepath.Base(folder)), err
	}
	return filepath.EvalSymlinks(folder)
}

// target is the path to write, refusing one that a linked folder leads out of
// home or into a protected folder.
func (m *machine) target(rel string) (string, error) {
	if err := checkPath(rel); err != nil {
		return "", err
	}
	full := m.path(rel)
	parent, err := resolve(filepath.Dir(full))
	if err != nil {
		return "", err
	}
	actual, err := filepath.Rel(m.home, filepath.Join(parent, filepath.Base(full)))
	if err != nil || !filepath.IsLocal(actual) {
		return "", fmt.Errorf("~/%s is in a folder that links outside your home; nothing was written there", rel)
	}
	if err := checkPath(actual); err != nil {
		return "", err
	}
	if info, err := os.Lstat(full); err == nil && info.IsDir() {
		return "", fmt.Errorf("~/%s is a folder here and a file in the saved setup", rel)
	}
	return full, nil
}

func (m *machine) putFile(rel string, data []byte, mode fs.FileMode) error {
	target, err := m.target(rel)
	if err != nil {
		return err
	}
	return writeBytes(target, data, mode)
}

func (m *machine) putLink(rel, link string) error {
	target, err := m.target(rel)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	if err := os.Remove(target); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Symlink(link, target)
}

type backup struct {
	Created   []string          `json:"created"`
	Files     []string          `json:"files"`
	Links     map[string]string `json:"links"`
	Repos     []string          `json:"repos"`
	GSettings map[string]string `json:"gsettings"`
	Theme     string            `json:"theme"`
}

func (p *plan) backUp() (string, error) {
	m := p.m
	if err := os.MkdirAll(m.backups(), 0o700); err != nil {
		return "", err
	}
	// Named by time, to the nanosecond, so names sort in order.
	folder := filepath.Join(m.backups(), time.Now().Format("20060102-150405.000000000"))
	if err := os.Mkdir(folder, 0o700); err != nil {
		return "", err
	}
	record := backup{Links: map[string]string{}, Repos: sortedKeys(p.repos), GSettings: map[string]string{}}
	if m.live {
		record.GSettings = m.gsettings(sortedKeys(p.settings))
		if p.theme != "" {
			record.Theme = m.theme()
		}
	}
	for _, rel := range slices.Concat(p.files(), sortedKeys(p.links)) {
		source, err := m.target(rel)
		if err != nil {
			return "", err
		}
		info, err := os.Lstat(source)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			record.Created = append(record.Created, rel)
		case err != nil:
			return "", err
		case info.Mode()&fs.ModeSymlink != 0:
			if record.Links[rel], err = os.Readlink(source); err != nil {
				return "", err
			}
		default:
			data, err := os.ReadFile(source)
			if err != nil {
				return "", err
			}
			if err := writeBytes(filepath.Join(folder, "home", rel), data, info.Mode().Perm()); err != nil {
				return "", err
			}
			record.Files = append(record.Files, rel)
		}
	}
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return "", err
	}
	return folder, writeBytes(filepath.Join(folder, "backup.json"), data, 0o600)
}

var githubSSH = regexp.MustCompile(`^(?:git@github\.com:|ssh://git@github\.com/)(.+)$`)

func (m *machine) clone(repo repository, target string) bool {
	quiet := command{env: []string{"GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -o BatchMode=yes"}}
	addresses := []string{repo.URL}
	if match := githubSSH.FindStringSubmatch(repo.URL); match != nil {
		// A new machine may not have an SSH key yet.
		addresses = append(addresses, "https://github.com/"+match[1])
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return false
	}
	for _, address := range addresses {
		args := []string{"clone", "--quiet", "--", address, target}
		if strings.HasPrefix(address, "https://github.com/") {
			args = append([]string{"-c", "credential.helper=!gh auth git-credential"}, args...)
		}
		if m.app.runIn(quiet, "git", args...).ok() {
			if !m.app.run("git", "-C", target, "reset", "--hard", "--quiet", repo.Commit).ok() {
				m.app.warn("%s: the saved commit is gone, using the latest instead", filepath.Base(target))
			}
			return true
		}
		// Git removes what a failed clone made, and the target didn't exist.
	}
	return false
}

// install runs a package command with the terminal attached, since these ask
// for a password and show progress.
func (a *App) install(names []string, command ...string) bool {
	program := a.lookPath(command[0])
	if program == "" {
		return false
	}
	cmd := exec.Command(program, slices.Concat(command[1:], names)...)
	cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr = a.Env, a.In, a.Out, a.Err
	return cmd.Run() == nil
}

func (p *plan) apply() (problems []string, err error) {
	m, app := p.m, p.m.app
	problem := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	folder, err := p.backUp()
	if err != nil {
		return nil, fmt.Errorf("couldn't make a backup, so nothing was changed: %w", err)
	}
	app.say("\nBacked up what will change to %s", folder)

	for _, group := range []struct {
		label   string
		names   []string
		command []string
	}{
		{"packages", p.packages, []string{"omarchy", "pkg", "add"}},
		{"AUR packages", p.aur, []string{"omarchy", "pkg", "aur", "add"}},
	} {
		if len(group.names) > 0 {
			app.say("\nInstalling %s...", group.label)
			if !app.install(group.names, group.command...) {
				problem("some %s did not install: %s", group.label, strings.Join(group.names, " "))
			}
		}
	}

	for _, rel := range sortedKeys(p.repos) {
		app.say("Downloading ~/%s", rel)
		target, err := m.target(rel)
		if err != nil {
			problem("%v", err)
		} else if !m.clone(p.repos[rel], target) {
			problem("could not download ~/%s from %s", rel, p.repos[rel].URL)
		}
	}
	for _, rel := range p.files() {
		mode, _ := parseMode(p.b.manifest.Files[rel].Mode)
		if err := m.putFile(rel, p.data[rel], mode); err != nil {
			problem("could not write ~/%s: %v", rel, err)
		}
	}
	for _, rel := range sortedKeys(p.links) {
		if err := m.putLink(rel, p.links[rel]); err != nil {
			problem("could not link ~/%s: %v", rel, err)
		}
	}
	for _, name := range p.extensions {
		if !app.run("code", "--install-extension", name).ok() {
			problem("could not install the VS Code extension %s", name)
		}
	}
	if m.live {
		problems = append(problems, app.refresh(p.settings, p.theme)...)
		problems = append(problems, p.missingPrograms()...)
	}
	return problems, nil
}

func (a *App) refresh(settings map[string]string, theme string) (problems []string) {
	for _, name := range sortedKeys(settings) {
		fields := strings.Fields(name)
		if len(fields) != 2 || !a.run("gsettings", "set", fields[0], fields[1], settings[name]).ok() {
			problems = append(problems, "could not set "+name)
		} else if fields[1] == "cursor-theme" {
			a.run("hyprctl", "setcursor", strings.Trim(settings[name], "'"), "24")
		}
	}
	if theme != "" && !a.run("omarchy", "theme", "set", theme).ok() {
		problems = append(problems, "could not set the theme "+theme)
	}
	if a.getenv("HYPRLAND_INSTANCE_SIGNATURE") != "" {
		a.run("hyprctl", "reload")
		time.Sleep(time.Second)
		if errors := strings.TrimSpace(a.run("hyprctl", "configerrors").out); errors != "" {
			problems = append(problems, "Hyprland reports config errors:\n"+errors)
		}
	}
	return problems
}

var execLine = regexp.MustCompile(`(?m)^Exec="?([^\s"]+)`)

// missingPrograms names launchers whose program isn't here, for apps installed
// outside the package manager.
func (p *plan) missingPrograms() (missing []string) {
	for _, rel := range p.files() {
		if !strings.HasSuffix(rel, ".desktop") || !strings.Contains(rel, "/applications/") {
			continue
		}
		if match := execLine.FindSubmatch(p.data[rel]); match != nil && p.m.app.lookPath(string(match[1])) == "" {
			missing = append(missing, fmt.Sprintf("%s needs %s, which isn't installed",
				strings.TrimSuffix(path.Base(rel), ".desktop"), match[1]))
		}
	}
	return missing
}

var errProblems = errors.New("finished with problems")

func load(m *machine, b *bundle, o options) error {
	if m.live {
		saved, here := b.manifest.Omarchy, m.omarchyVersion()
		if saved != "" && here != "" && saved != here {
			m.app.warn("this setup is from Omarchy %s, and this is %s; some settings may not fit", saved, here)
		}
	}
	p, err := newPlan(m, b, o)
	if err != nil {
		return err
	}
	p.show(o.diff)
	if p.empty() {
		m.app.say("Nothing to change.")
		return nil
	}
	if o.dryRun {
		m.app.say("Dry run: nothing was changed.")
		return nil
	}
	if ok, err := m.app.confirm("\nLoad this setup?", o.yes); err != nil {
		return err
	} else if !ok {
		return errors.New("nothing was changed")
	}
	problems, err := p.apply()
	if err != nil {
		return err
	}
	after := "Log out and back in for everything to take effect. To go back: maison undo"
	if len(problems) == 0 {
		m.app.say("\nLoaded.\n%s", after)
		return nil
	}
	m.app.say("\nLoaded, with problems:")
	for _, problem := range problems {
		m.app.say("  - %s", problem)
	}
	m.app.say(after)
	return errProblems
}

func undo(m *machine, o options) error {
	records, _ := filepath.Glob(filepath.Join(m.backups(), "*", "backup.json"))
	if len(records) == 0 {
		return errors.New("there is no load to undo")
	}
	slices.Sort(records)
	record := records[len(records)-1]
	folder := filepath.Dir(record)
	var saved backup
	data, err := os.ReadFile(record)
	if err == nil {
		err = json.Unmarshal(data, &saved)
	}
	if err != nil {
		return fmt.Errorf("can't read the backup %s: %w", folder, err)
	}

	m.app.say("Undoing the load of %s: putting back %d files and removing %d it added. Changes made to them since are lost.",
		strings.Split(filepath.Base(folder), ".")[0], len(saved.Files)+len(saved.Links), len(saved.Created))
	if ok, err := m.app.confirm("Undo it?", o.yes); err != nil {
		return err
	} else if !ok {
		return errors.New("nothing was changed")
	}

	var problems []error
	for _, rel := range saved.Created {
		target, err := m.target(rel)
		if err == nil {
			err = os.Remove(target)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			problems = append(problems, err)
		}
	}
	for _, rel := range saved.Files {
		source := filepath.Join(folder, "home", rel)
		info, err := os.Stat(source)
		if err == nil {
			var data []byte
			if data, err = os.ReadFile(source); err == nil {
				err = m.putFile(rel, data, info.Mode().Perm())
			}
		}
		if err != nil {
			problems = append(problems, err)
		}
	}
	for rel, link := range saved.Links {
		if err := m.putLink(rel, link); err != nil {
			problems = append(problems, err)
		}
	}
	if m.live {
		for _, text := range m.app.refresh(saved.GSettings, saved.Theme) {
			problems = append(problems, errors.New(text))
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("some of it could not be undone; the backup is still in %s:\n%w", folder, errors.Join(problems...))
	}
	// Kept, but no longer the load to undo.
	if err := os.Rename(record, filepath.Join(folder, "undone.json")); err != nil {
		return err
	}
	m.app.say("Undone. Installed packages and extensions were left in place.")
	if len(saved.Repos) > 0 {
		m.app.say("So were these downloads: ~/%s", strings.Join(saved.Repos, ", ~/"))
	}
	return nil
}
