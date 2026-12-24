package maison

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var remoteName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._][A-Za-z0-9._-]*$`)

func (a *App) checkRemote(name string) error {
	if !remoteName.MatchString(name) {
		return fmt.Errorf("%q isn't a GitHub repo; use the form org/repo", name)
	}
	if a.lookPath("gh") == "" {
		return errors.New("the GitHub command-line tool is not installed; run: omarchy pkg add github-cli")
	}
	if !a.run("gh", "auth", "status", "--hostname", "github.com").ok() {
		return errors.New("you're not signed in to GitHub; run: gh auth login")
	}
	return nil
}

func (a *App) git(folder string, args ...string) error {
	r := a.runIn(command{dir: folder, env: []string{"GIT_TERMINAL_PROMPT=0"}}, "git", append([]string{
		"-c", "credential.helper=", "-c", "credential.helper=!gh auth git-credential"}, args...)...)
	if !r.ok() {
		return fmt.Errorf("git %s failed: %s", args[0], r.message())
	}
	return nil
}

// visibility is public, private or internal, or empty for a repo that doesn't
// exist or can't be seen.
func (a *App) visibility(name string) (string, error) {
	r := a.run("gh", "repo", "view", name, "--json", "visibility", "--jq", ".visibility")
	if r.ok() {
		return strings.ToLower(strings.TrimSpace(r.out)), nil
	}
	if strings.Contains(strings.ToLower(r.err), "could not resolve to a repository") {
		return "", nil
	}
	return "", fmt.Errorf("can't look up %s: %s", name, r.message())
}

func remoteSave(m *machine, o options, name string) error {
	app := m.app
	if err := app.checkRemote(name); err != nil {
		return err
	}
	seen, err := app.visibility(name)
	if err != nil {
		return err
	}
	if seen == "public" && !o.public {
		return fmt.Errorf("%s is public, so anyone could read your settings. Add --public if you want that", name)
	}
	b, err := m.prepareSave(o)
	if err != nil {
		return err
	}
	if seen == "" {
		kind := "private"
		if o.public {
			kind = "public"
		}
		if ok, err := app.confirm(fmt.Sprintf("%s doesn't exist, or you can't see it. Create it as a %s repo?", name, kind), o.yes); err != nil {
			return err
		} else if !ok {
			return errors.New("nothing was saved")
		}
		if r := app.run("gh", "repo", "create", name, "--"+kind); !r.ok() {
			return fmt.Errorf("could not create %s: %s", name, r.message())
		}
	}

	temporary, err := os.MkdirTemp("", "maison-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temporary)
	folder := filepath.Join(temporary, "repo")
	if err := app.git("", "clone", "--quiet", "--", "https://github.com/"+name+".git", folder); err != nil {
		return err
	}
	entries, err := os.ReadDir(folder)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(folder, manifestName)); err != nil && len(entries) > 1 {
		return fmt.Errorf("%s already holds something else; use an empty repo", name)
	}
	if err := b.writeFolder(folder); err != nil {
		return err
	}
	// Forced, so a personal ignore file can't drop part of the setup.
	if err := app.git(folder, "add", "--all", "--force"); err != nil {
		return err
	}
	if app.git(folder, "diff", "--cached", "--quiet") == nil {
		app.say("%s is already up to date.", name)
		return nil
	}
	message := o.message
	if message == "" {
		message = "Save setup with maison"
	}
	if err := app.git(folder, "commit", "--quiet", "-m", message); err != nil {
		return err
	}
	if err := app.git(folder, "push", "--quiet", "origin", "HEAD"); err != nil {
		return err
	}
	app.say("Saved to https://github.com/%s:", name)
	app.describe(b)
	return nil
}

func remoteLoad(m *machine, o options, name string) error {
	if err := m.app.checkRemote(name); err != nil {
		return err
	}
	temporary, err := os.MkdirTemp("", "maison-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temporary)
	folder := filepath.Join(temporary, "repo")
	if err := m.app.git("", "clone", "--quiet", "--depth", "1", "--", "https://github.com/"+name+".git", folder); err != nil {
		return err
	}
	b, err := readBundleFolder(folder, name)
	if err != nil {
		return err
	}
	return load(m, b, o)
}
