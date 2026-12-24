package maison

import (
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"
)

//go:embed default.toml
var defaultConfig string

type hardwareText struct {
	File string `toml:"file" json:"file"`
	Text string `toml:"text" json:"text"`
}

type hardware struct {
	Files    []string       `toml:"files" json:"files"`
	Packages []string       `toml:"packages" json:"packages"`
	Text     []hardwareText `toml:"text" json:"text"`
}

type config struct {
	Include      []string `toml:"include"`
	Exclude      []string `toml:"exclude"`
	Repos        []string `toml:"repos"`
	GSettings    []string `toml:"gsettings"`
	AllowSecrets []string `toml:"allow_secrets"`
	Hardware     hardware `toml:"hardware"`
}

// machine is the home folder being read or written, and the desktop around it.
type machine struct {
	app  *App
	home string
	// With --home, only files are touched: no packages, settings or reloads.
	live bool
}

func newMachine(app *App, home string) (*machine, error) {
	actual, err := filepath.EvalSymlinks(app.getenv("HOME"))
	if err != nil {
		return nil, fmt.Errorf("can't find your home folder: %w", err)
	}
	if home == "" {
		return &machine{app, actual, true}, nil
	}
	if home, err = filepath.Abs(home); err == nil {
		home, err = filepath.EvalSymlinks(home)
	}
	if err != nil {
		return nil, err
	}
	return &machine{app, home, home == actual}, nil
}

func (m *machine) path(rel string) string { return filepath.Join(m.home, rel) }
func (m *machine) configPath() string     { return m.path(".config/maison/maison.toml") }
func (m *machine) backups() string        { return m.path(".local/state/maison/backups") }

func (m *machine) config() (*config, error) {
	text, source := defaultConfig, "the default settings"
	if data, err := os.ReadFile(m.configPath()); err == nil {
		text, source = string(data), m.configPath()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	c := &config{}
	if _, err := toml.Decode(text, c); err != nil {
		return nil, fmt.Errorf("can't read %s: %w", source, err)
	}
	return c, nil
}

func (m *machine) theme() string {
	data, _ := os.ReadFile(m.path(".local/state/omarchy/current/theme.name"))
	return strings.TrimSpace(string(data))
}

// gsettings reads the named settings, each a schema and a key. Ones this
// machine doesn't have are left out.
func (m *machine) gsettings(names []string) map[string]string {
	found := map[string]string{}
	for _, name := range names {
		if r := m.app.run("gsettings", append([]string{"get"}, strings.Fields(name)...)...); r.ok() {
			found[name] = strings.TrimSpace(r.out)
		}
	}
	return found
}

var patterns sync.Map

// wildcard matches as in the shell, except that * also crosses slashes.
func wildcard(pattern, name string) bool {
	re, ok := patterns.Load(pattern)
	if !ok {
		quoted := strings.NewReplacer(`\*`, `.*`, `\?`, `.`).Replace(regexp.QuoteMeta(pattern))
		re, _ = patterns.LoadOrStore(pattern, regexp.MustCompile(`(?s)^`+quoted+`$`))
	}
	return re.(*regexp.Regexp).MatchString(name)
}

// matches reports whether a path fits any pattern. A pattern without a slash
// is compared with each file and folder name along the path.
func matches(rel string, list []string) bool {
	for _, pattern := range list {
		if strings.Contains(pattern, "/") {
			if wildcard(pattern, rel) || wildcard(pattern+"/*", rel) {
				return true
			}
			continue
		}
		for _, part := range strings.Split(rel, "/") {
			if wildcard(pattern, part) {
				return true
			}
		}
	}
	return false
}

// protected folders are never saved, and never written whatever a saved setup
// contains.
var protected = []string{".ssh", ".gnupg", ".local/share/keyrings", ".config/gh", ".local/state/maison"}

func isProtected(rel string) bool {
	for _, folder := range protected {
		if rel == folder || strings.HasPrefix(rel, folder+"/") {
			return true
		}
	}
	return false
}

func checkPath(rel string) error {
	if rel == "." || !fs.ValidPath(rel) || path.Clean(rel) != rel || strings.Contains(rel, "\x00") {
		return fmt.Errorf("refusing an unsafe path in the saved setup: %q", rel)
	}
	if isProtected(rel) {
		return fmt.Errorf("refusing to write %s: maison never touches credentials", rel)
	}
	return nil
}
