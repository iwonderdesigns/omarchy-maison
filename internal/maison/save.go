package maison

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

type secretPattern struct {
	kind string
	re   *regexp.Regexp
	// The value, the first group, must have a digit: words alone aren't tokens.
	digit bool
}

var secretPatterns = []secretPattern{
	{"private key", regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`), false},
	{"GitHub token", regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,})`), false},
	{"API key", regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}`), false},
	{"Slack token", regexp.MustCompile(`\bxox[abeoprs]-[A-Za-z0-9-]{10,}`), false},
	{"AWS key", regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`), false},
	{"Google key", regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}`), false},
	{"password in a URL", regexp.MustCompile(`\b[a-z][a-z0-9+.-]*://[^\s/:@"']+:[^\s/@"'$]{6,}@`), false},
	{"password or token", regexp.MustCompile(
		`(?i)(?:password|passwd|secret|token|api[_-]?key)["']?\s*[:=]\s*["']?([A-Za-z0-9_/+=-]{16,})`), true},
}

func (p secretPattern) found(line string) bool {
	for _, match := range p.re.FindAllStringSubmatch(line, -1) {
		if !p.digit || strings.ContainsAny(match[1], "0123456789") {
			return true
		}
	}
	return false
}

type secret struct {
	rel, kind string
	line      int
}

func findSecrets(b *bundle, allowed []string) []secret {
	var found []secret
	for _, rel := range sortedKeys(b.contents) {
		if matches(rel, allowed) {
			continue
		}
		for i, line := range strings.Split(string(b.contents[rel]), "\n") {
			for _, pattern := range secretPatterns {
				if pattern.found(line) {
					found = append(found, secret{rel, pattern.kind, i + 1})
					break
				}
			}
		}
	}
	return found
}

var urlLogin = regexp.MustCompile(`^https://[^/]*@`)

// publishedRepo is the address and commit of an unmodified, pushed checkout.
func (m *machine) publishedRepo(folder string) (repository, bool) {
	none := repository{}
	if info, err := os.Lstat(folder); err != nil || !info.IsDir() {
		return none, false
	}
	if _, err := os.Lstat(filepath.Join(folder, ".git")); err != nil {
		return none, false
	}
	git := func(args ...string) (string, bool) {
		r := m.app.run("git", append([]string{"-C", folder}, args...)...)
		return strings.TrimSpace(r.out), r.ok()
	}
	// As written, before any insteadOf rule of this machine.
	url, _ := git("config", "--get", "remote.origin.url")
	commit, _ := git("rev-parse", "HEAD")
	status, ok := git("status", "--porcelain")
	pushed, _ := git("branch", "-r", "--contains", "HEAD")
	if !ok || status != "" || pushed == "" || !commitID.MatchString(commit) ||
		!repoURL.MatchString(url) || urlLogin.MatchString(url) {
		return none, false
	}
	return repository{commit, url}, true
}

// find lists the paths a pattern names, relative to home.
func (m *machine) find(pattern string) ([]string, error) {
	if !strings.ContainsAny(pattern, "*?[") {
		if _, err := os.Lstat(m.path(pattern)); err != nil {
			return nil, nil
		}
		return []string{pattern}, nil
	}
	found, err := fs.Glob(os.DirFS(m.home), pattern)
	if err != nil {
		return nil, fmt.Errorf("bad pattern %q in the settings: %w", pattern, err)
	}
	return found, nil
}

func (m *machine) collect(c *config) (*bundle, error) {
	b := &bundle{contents: map[string][]byte{}, manifest: manifest{
		Format: formatVersion, Home: m.home, Hardware: c.Hardware, Theme: m.theme(),
		Files: map[string]fileInfo{}, Links: map[string]string{}, Repos: map[string]repository{},
		GSettings: map[string]string{}, Packages: []string{}, AUR: []string{}, Extensions: []string{},
	}}

	for _, pattern := range c.Repos {
		found, err := m.find(path.Clean(pattern))
		if err != nil {
			return nil, err
		}
		for _, rel := range found {
			if repo, ok := m.publishedRepo(m.path(rel)); ok {
				b.manifest.Repos[rel] = repo
			}
		}
	}

	var visit func(string) error
	visit = func(rel string) error {
		if _, ok := b.manifest.Repos[rel]; ok || isProtected(rel) || matches(rel, c.Exclude) {
			return nil
		}
		unreadable := func(err error) error {
			if errors.Is(err, fs.ErrPermission) {
				m.app.warn("can't read %s, leaving it out", rel)
				return nil
			}
			return err
		}
		full := m.path(rel)
		info, err := os.Lstat(full)
		if err != nil {
			return unreadable(err)
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(full)
			if err != nil {
				return unreadable(err)
			}
			b.manifest.Links[rel] = target
		case info.IsDir():
			children, err := os.ReadDir(full)
			if err != nil {
				return unreadable(err)
			}
			for _, child := range children {
				if err := visit(path.Join(rel, child.Name())); err != nil {
					return err
				}
			}
		case info.Mode().IsRegular():
			if info.Size() > maxFile {
				m.app.warn("%s is over %d MB, leaving it out", rel, maxFile>>20)
				return nil
			}
			data, err := os.ReadFile(full)
			if err != nil {
				return unreadable(err)
			}
			b.contents[rel] = data
			b.manifest.Files[rel] = fileInfo{fmt.Sprintf("%o", info.Mode().Perm())}
		}
		return nil
	}
	for _, pattern := range slices.Concat(c.Include, c.Hardware.Files) {
		pattern = path.Clean(pattern)
		if !fs.ValidPath(pattern) || pattern == "." {
			return nil, fmt.Errorf("%q in the settings isn't a path inside your home folder", pattern)
		}
		found, err := m.find(pattern)
		if err != nil {
			return nil, err
		}
		for _, rel := range found {
			if err := visit(rel); err != nil {
				return nil, err
			}
		}
	}

	if m.live {
		b.manifest.Omarchy = m.omarchyVersion()
		b.manifest.GSettings = m.gsettings(c.GSettings)
		b.manifest.Packages = m.app.words("pacman", "-Qqen")
		b.manifest.AUR = m.app.words("pacman", "-Qqem")
		for _, name := range m.app.words("code", "--list-extensions") {
			if extensionName.MatchString(name) {
				b.manifest.Extensions = append(b.manifest.Extensions, name)
			}
		}
		slices.Sort(b.manifest.Extensions)
	}
	return b, nil
}

func (m *machine) omarchyVersion() string {
	return strings.TrimSpace(m.app.run("omarchy", "version").out)
}

func (m *machine) prepareSave(o options) (*bundle, error) {
	c, err := m.config()
	if err != nil {
		return nil, err
	}
	b, err := m.collect(c)
	if err != nil {
		return nil, err
	}
	if secrets := findSecrets(b, c.AllowSecrets); len(secrets) > 0 {
		m.app.say("These look like they hold a secret:")
		for _, s := range secrets {
			m.app.say("  ~/%s:%d  (%s)", s.rel, s.line, s.kind)
		}
		if !o.skipFlagged {
			return nil, errors.New("nothing was saved. Leave these files out with --skip-flagged, or, if they are safe, " +
				"add them to allow_secrets in ~/.config/maison/maison.toml (maison config creates it)")
		}
		for _, s := range secrets {
			delete(b.contents, s.rel)
			delete(b.manifest.Files, s.rel)
		}
		m.app.say("Leaving those files out.")
	}
	if len(b.contents) == 0 {
		return nil, errors.New("found nothing to save")
	}
	return b, nil
}

func (a *App) describe(b *bundle) {
	m := b.manifest
	a.say("  %d files, %d links", len(m.Files), len(m.Links))
	a.say("  %d plugins, themes and tools to download again from Git", len(m.Repos))
	a.say("  %d packages, %d from the AUR, %d VS Code extensions", len(m.Packages), len(m.AUR), len(m.Extensions))
	if m.Theme != "" {
		a.say("  theme: %s", m.Theme)
	}
}

func save(m *machine, o options, target string) error {
	if info, err := os.Stat(target); err == nil && info.IsDir() {
		return fmt.Errorf("%s is a folder; give a file name", target)
	}
	b, err := m.prepareSave(o)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(target); err == nil {
		if ok, err := m.app.confirm("Replace "+target+"?", o.yes); err != nil {
			return err
		} else if !ok {
			return errors.New("nothing was saved")
		}
	}
	if err := b.writeFile(target); err != nil {
		return err
	}
	info, err := os.Stat(target)
	if err != nil {
		return err
	}
	m.app.say("Saved to %s (%.1f MB):", target, float64(info.Size())/(1<<20))
	m.app.describe(b)
	return nil
}

func createConfig(m *machine) error {
	if _, err := os.Lstat(m.configPath()); err == nil {
		m.app.say("%s already exists; edit it to change what is saved.", m.configPath())
		return nil
	}
	if err := writeBytes(m.configPath(), []byte(defaultConfig), 0o644); err != nil {
		return err
	}
	m.app.say("Created %s; edit it to change what is saved.", m.configPath())
	return nil
}
