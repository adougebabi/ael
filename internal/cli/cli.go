// Package cli is the v3 `ael` command: a thin client for agents and people
// in a checkout, plus operator commands that run the server.
package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Version is the release version; scripts read it from this line.
var Version = "0.3.4"

// Build identifies the exact build; set with -ldflags "-X ael/internal/cli.Build=...".
var Build = "dev"

// Env is everything a command touches outside its arguments, so tests can
// run commands in isolation.
type Env struct {
	Dir       string // working directory
	ConfigDir string // per-user config, holds credentials
	Stdin     io.Reader
	Stdout    io.Writer
	Stderr    io.Writer
	Getenv    func(string) string
	// Executable is the binary upgrade replaces; empty means this process.
	Executable string
	// Probe runs a candidate binary's `version --json`; tests replace it.
	Probe func(path string) (string, error)
}

// DefaultEnv uses the process environment.
func DefaultEnv() *Env {
	dir, _ := os.Getwd()
	cfg := os.Getenv("AEL_CONFIG_DIR")
	if cfg == "" {
		if base, err := os.UserConfigDir(); err == nil {
			cfg = filepath.Join(base, "ael")
		}
	}
	return &Env{Dir: dir, ConfigDir: cfg, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Getenv: os.Getenv}
}

type command struct {
	summary string
	run     func(e *Env, args []string) error
}

var commands map[string]command

func init() {
	commands = map[string]command{
		"init":    {"connect this checkout to a server: ael init --server URL --project ID", cmdInit},
		"login":   {"store a project token for this checkout (read from stdin)", cmdLogin},
		"context": {"sync, then print the working rules, direction and applicable specs", cmdContext},
		"sync":    {"push .ael knowledge and write approved changes into the checkout", cmdSync},
		"task":    {"next | list | show | create | take | release | done | pass | back | confirm | cancel | verify", cmdTask},
		"decide":  {"ask | list | <ID> --choice: raise or answer decisions", cmdDecide},
		"spec":    {"propose | review | lint: propose a knowledge change, review one (person), or check specs", cmdSpec},
		"inbox":   {"what waits for a person", cmdInbox},
		"report":  {"make a periodic direction report (person only), or list them", cmdReport},
		"migrate": {"v2 export-tasks | plan | apply: move an AEL v2 project to v3", cmdMigrate},
		"server":  {"start | user | project | token | backup: run and administer a server", cmdServer},
		"version": {"print the version; --check compares with the server", cmdVersion},
		"upgrade": {"replace this ael with the version the server recommends (signed release or --from FILE)", cmdUpgrade},
	}
}

// Run executes one command line and returns the process exit code.
func Run(e *Env, args []string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		usage(e.Stdout)
		return 0
	}
	c, ok := commands[args[0]]
	if !ok {
		fmt.Fprintf(e.Stderr, "ael: unknown command %q\n\n", args[0])
		usage(e.Stderr)
		return 2
	}
	if err := c.run(e, args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintln(e.Stderr, "ael:", err)
		return 1
	}
	return 0
}

func usage(w io.Writer) {
	fmt.Fprintf(w, "ael %s — rails for agent loops\n\nUsage: ael <command> [arguments]\n\n", Version)
	names := make([]string, 0, len(commands))
	for n := range commands {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Fprintf(w, "  %-8s %s\n", n, commands[n].summary)
	}
	fmt.Fprintln(w, "\nMost commands accept --json for machine-readable output.")
}

// flags is a flag set that also accepts positional arguments before flags,
// so `ael task done T-1 --summary x` works.
type flags struct {
	*flag.FlagSet
	json bool
}

func newFlags(e *Env, name string) *flags {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(e.Stderr)
	f := &flags{FlagSet: fs}
	fs.BoolVar(&f.json, "json", false, "print JSON")
	return f
}

// parse returns the positional arguments, wherever they appear.
func (f *flags) parse(args []string) ([]string, error) {
	var pos []string
	for {
		if err := f.Parse(args); err != nil {
			return nil, err
		}
		rest := f.Args()
		if len(rest) == 0 {
			return pos, nil
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
}

type list []string

func (l *list) String() string { return strings.Join(*l, ",") }
func (l *list) Set(v string) error {
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			*l = append(*l, s)
		}
	}
	return nil
}

// repeat collects a flag given several times, keeping commas.
type repeat []string

func (r *repeat) String() string     { return strings.Join(*r, "; ") }
func (r *repeat) Set(v string) error { *r = append(*r, v); return nil }

func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// ProjectFile is the repository's link to its server. It holds no secrets.
const ProjectFile = ".ael/project.json"

// ProjectConfig is the content of .ael/project.json.
type ProjectConfig struct {
	Server  string `json:"server"`
	Project string `json:"project"`
}

// findRoot walks up from dir to the checkout that has .ael/project.json.
func findRoot(dir string) (string, error) {
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, filepath.FromSlash(ProjectFile))); err == nil {
			return d, nil
		}
		if filepath.Dir(d) == d {
			return "", fmt.Errorf("no %s found from %s upward; run ael init first", ProjectFile, dir)
		}
	}
}

func loadProject(root string) (*ProjectConfig, error) {
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(ProjectFile)))
	if err != nil {
		return nil, err
	}
	var c ProjectConfig
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", ProjectFile, err)
	}
	if c.Server == "" || c.Project == "" {
		return nil, fmt.Errorf("%s needs server and project", ProjectFile)
	}
	c.Server = strings.TrimRight(c.Server, "/")
	return &c, nil
}

func gitHead(root string) string {
	out, err := exec.Command("git", "-C", root, "rev-parse", "--short=12", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
