package maison

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
)

type options struct {
	yes, skipFlagged, dryRun, diff, noPackages, includeHardware, public bool
	home, message                                                       string
}

type subcommand struct {
	name, argument, about string
	saving, loading       bool
	run                   func(*machine, options, string) error
}

var commands = []subcommand{
	{name: "save", argument: "FILE", about: "Save this setup to a file", saving: true, run: save},
	{name: "load", argument: "FILE", about: "Load a setup from a file", loading: true,
		run: func(m *machine, o options, file string) error {
			b, err := readBundleFile(file)
			if err != nil {
				return err
			}
			return load(m, b, o)
		}},
	{name: "remote save", argument: "ORG/REPO", about: "Save this setup to a GitHub repo", saving: true, run: remoteSave},
	{name: "remote load", argument: "ORG/REPO", about: "Load a setup from a GitHub repo", loading: true, run: remoteLoad},
	{name: "undo", about: "Put back the files the last load changed",
		run: func(m *machine, o options, _ string) error { return undo(m, o) }},
	{name: "config", about: "Create a settings file, to change what is saved",
		run: func(m *machine, _ options, _ string) error { return createConfig(m) }},
}

func usage(w io.Writer) {
	fmt.Fprint(w, "Save an Omarchy setup and load it on another machine.\n\nUsage:\n")
	for _, c := range commands {
		fmt.Fprintf(w, "  maison %-23s %s\n", strings.TrimSpace(c.name+" "+c.argument), c.about)
	}
	fmt.Fprint(w, "\nmaison COMMAND --help lists a command's options.\nmaison --version prints the version.\n")
}

func (c subcommand) flags(o *options) *flag.FlagSet {
	f := flag.NewFlagSet(c.name, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	toggle := func(target *bool, name, short, about string) {
		f.BoolVar(target, name, false, about)
		if short != "" {
			f.BoolVar(target, short, false, "short for --"+name)
		}
	}
	toggle(&o.yes, "yes", "y", "don't ask before going ahead")
	f.StringVar(&o.home, "home", "", "use another home `folder`; only files are touched")
	if c.saving {
		toggle(&o.skipFlagged, "skip-flagged", "", "leave out files that seem to hold a secret")
	}
	if c.loading {
		toggle(&o.dryRun, "dry-run", "n", "only show what would change")
		toggle(&o.diff, "diff", "", "show the changes inside each file")
		toggle(&o.noPackages, "no-packages", "", "don't install packages or extensions")
		toggle(&o.includeHardware, "include-hardware", "", "also load monitor layout, drivers and other hardware settings")
	}
	if c.name == "remote save" {
		toggle(&o.public, "public", "", "allow a public repo")
		f.StringVar(&o.message, "message", "", "commit `text`")
		f.StringVar(&o.message, "m", "", "short for --message")
	}
	return f
}

func (c subcommand) help(w io.Writer) {
	fmt.Fprintf(w, "%s.\n\nUsage: maison %s [options]\n\nOptions:\n", c.about, strings.TrimSpace(c.name+" "+c.argument))
	f := c.flags(&options{})
	f.VisitAll(func(entry *flag.Flag) {
		if strings.HasPrefix(entry.Usage, "short for ") {
			return
		}
		value, about := flag.UnquoteUsage(entry)
		name := strings.TrimSpace("--" + entry.Name + " " + value)
		f.VisitAll(func(other *flag.Flag) {
			if other.Usage == "short for --"+entry.Name {
				name = "-" + other.Name + ", " + name
			}
		})
		fmt.Fprintf(w, "  %-22s %s\n", name, about)
	})
}

// parse reads options wherever they are, before or after the argument.
func parse(f *flag.FlagSet, args []string) (rest []string, err error) {
	for {
		if err := f.Parse(args); err != nil {
			return nil, err
		}
		consumed := len(args) - f.NArg()
		if consumed > 0 && args[consumed-1] == "--" {
			return append(rest, f.Args()...), nil
		}
		if f.NArg() == 0 {
			return rest, nil
		}
		rest, args = append(rest, f.Arg(0)), f.Args()[1:]
	}
}

// Run runs one command and returns the exit status.
func (a *App) Run(args []string) int {
	misuse := func(format string, values ...any) int {
		fmt.Fprintf(a.Err, "maison: "+format+"\n", values...)
		return 2
	}
	if len(args) == 0 {
		usage(a.Err)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		usage(a.Out)
		return 0
	case "--version", "version":
		a.say("maison %s", Version)
		return 0
	}
	name, rest := args[0], args[1:]
	if name == "remote" && len(rest) > 0 {
		if rest[0] == "-h" || rest[0] == "--help" {
			usage(a.Out)
			return 0
		}
		name, rest = name+" "+rest[0], rest[1:]
	}
	for _, c := range commands {
		if c.name != name {
			continue
		}
		var o options
		values, err := parse(c.flags(&o), rest)
		if errors.Is(err, flag.ErrHelp) {
			c.help(a.Out)
			return 0
		} else if err != nil {
			return misuse("%v; see maison %s --help", err, c.name)
		}
		value := ""
		if c.argument == "" && len(values) > 0 || c.argument != "" && len(values) != 1 {
			return misuse("usage: maison %s", strings.TrimSpace(c.name+" "+c.argument))
		} else if c.argument != "" {
			value = values[0]
		}
		m, err := newMachine(a, o.home)
		if err == nil {
			err = c.run(m, o, value)
		}
		if err != nil {
			if !errors.Is(err, errProblems) {
				fmt.Fprintf(a.Err, "maison: %v\n", err)
			}
			return 1
		}
		return 0
	}
	return misuse("there is no command %q; see maison --help", name)
}
