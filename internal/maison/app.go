package maison

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// App is one run of the program: its streams and its environment.
type App struct {
	In       io.Reader
	Out, Err io.Writer
	Env      []string
}

func (a *App) say(format string, args ...any)  { fmt.Fprintf(a.Out, format+"\n", args...) }
func (a *App) warn(format string, args ...any) { fmt.Fprintf(a.Err, "warning: "+format+"\n", args...) }

func (a *App) getenv(name string) string {
	for i := len(a.Env) - 1; i >= 0; i-- {
		if value, ok := strings.CutPrefix(a.Env[i], name+"="); ok {
			return value
		}
	}
	return ""
}

// lookPath finds a program the way a shell with this environment would.
func (a *App) lookPath(name string) string {
	runnable := func(path string) bool {
		info, err := os.Stat(path)
		return err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0
	}
	if strings.Contains(name, "/") {
		if runnable(name) {
			return name
		}
		return ""
	}
	for _, dir := range filepath.SplitList(a.getenv("PATH")) {
		if path := filepath.Join(dir, name); filepath.IsAbs(path) && runnable(path) {
			return path
		}
	}
	return ""
}

type result struct {
	out, err string
	code     int
}

func (r result) ok() bool { return r.code == 0 }

func (r result) message() string {
	if text := strings.TrimSpace(r.err); text != "" {
		return text
	}
	return strings.TrimSpace(r.out)
}

type command struct {
	dir   string
	env   []string
	stdin []byte
}

func (a *App) runIn(c command, name string, args ...string) result {
	path := a.lookPath(name)
	if path == "" {
		return result{err: name + " is not installed", code: 127}
	}
	var out, errs bytes.Buffer
	cmd := exec.Command(path, args...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = c.dir, append(append([]string{}, a.Env...), c.env...), &out, &errs
	if c.stdin != nil {
		cmd.Stdin = bytes.NewReader(c.stdin)
	}
	r := result{}
	if err := cmd.Run(); err != nil {
		r.code = 1
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			r.code = exit.ExitCode()
		} else {
			errs.WriteString(err.Error())
		}
	}
	r.out, r.err = out.String(), errs.String()
	return r
}

func (a *App) run(name string, args ...string) result { return a.runIn(command{}, name, args...) }

// words returns what a command printed, split on whitespace, or nothing if it
// failed.
func (a *App) words(name string, args ...string) []string {
	r := a.run(name, args...)
	if !r.ok() {
		return []string{}
	}
	return strings.Fields(r.out)
}

func (a *App) confirm(question string, yes bool) (bool, error) {
	if yes {
		return true, nil
	}
	fmt.Fprintf(a.Out, "%s [y/N] ", question)
	line, err := bufio.NewReader(a.In).ReadString('\n')
	if err != nil && line == "" {
		a.say("")
		return false, errors.New("this needs a yes or no; run it in a terminal, or add --yes")
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes", nil
}
