package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"ael/internal/hub"
	"ael/internal/task"
)

// Dashboard is the built dashboard, set by the main package; nil serves the API only.
var Dashboard fs.FS

// envInt reads a whole number from the environment; 0 when unset or invalid.
func envInt(e *Env, key string) int {
	n, err := strconv.Atoi(strings.TrimSpace(e.Getenv(key)))
	if err != nil {
		return 0
	}
	return n
}

func cmdServer(e *Env, args []string) error {
	if len(args) == 0 {
		return errors.New("server needs: start | user add | project add | token | backup")
	}
	sub, args := args[0], args[1:]
	if sub == "health" {
		return serverHealth(e, args)
	}
	if (sub == "user" || sub == "project") && len(args) > 0 && args[0] == "add" {
		args = args[1:]
	}
	f := newFlags(e, "server "+sub)
	data := f.String("data", e.Getenv("AEL_DATA_DIR"), "server data directory (or AEL_DATA_DIR)")
	addr := f.String("addr", "127.0.0.1:7340", "listen address")
	out := f.String("out", "", "backup: new empty directory")
	project := f.String("project", "", "project id")
	name := f.String("name", "", "project display name")
	label := f.String("label", "", "token: agent name shown in task history")
	kind := f.String("kind", hub.TokenAgent, "token: agent or human")
	user := f.String("user", "", "token: the person issuing it (human tokens act as this person)")
	recommend := f.String("recommend-client", "", "start: client version to recommend (default: this server's version)")
	backlog := f.Int("verify-backlog", envInt(e, "AEL_VERIFY_BACKLOG"), "start: tasks waiting for agent verification before developers stop starting new work (or AEL_VERIFY_BACKLOG; default 5)")
	pos, err := f.parse(args)
	if err != nil {
		return err
	}
	if *data == "" {
		return errors.New("--data or AEL_DATA_DIR is required")
	}
	dir, err := filepath.Abs(*data)
	if err != nil {
		return err
	}
	h, err := hub.Open(dir)
	if err != nil {
		return err
	}
	defer h.Close()
	switch sub {
	case "start":
		h.Version, h.RecommendedClient, h.VerifyBacklog = Version, *recommend, *backlog
		return serve(e, h, *addr)
	case "user":
		if len(pos) != 1 {
			return errors.New("usage: ael server user add NAME < password")
		}
		pw, err := readLine(e.Stdin)
		if err != nil {
			return err
		}
		if err := h.AddUser(pos[0], pw); err != nil {
			return err
		}
		fmt.Fprintf(e.Stdout, "已添加用户 %s\n", pos[0])
		return nil
	case "project":
		if len(pos) != 1 {
			return errors.New("usage: ael server project add ID [--name NAME]")
		}
		p, err := h.CreateProject(pos[0], *name)
		if err != nil {
			return err
		}
		fmt.Fprintf(e.Stdout, "已创建项目 %s（%s）\n", p.ID, p.Name)
		return nil
	case "token":
		if *project == "" || *user == "" {
			return errors.New("usage: ael server token --project ID --user PERSON [--kind agent --label NAME | --kind human]")
		}
		secret, info, err := h.IssueToken(*project, *kind, *label, task.Actor{Name: *user, Kind: task.Human})
		if err != nil {
			return err
		}
		fmt.Fprintln(e.Stdout, secret)
		fmt.Fprintf(e.Stderr, "token %d：%s %s，项目 %s。只显示这一次。\n", info.ID, info.Kind, info.Label, info.Project)
		return nil
	case "backup":
		if *out == "" {
			return errors.New("backup needs --out NEW_DIR")
		}
		if err := h.Backup(*out); err != nil {
			return err
		}
		fmt.Fprintf(e.Stdout, "已备份到 %s；恢复时把它作为 --data 目录启动即可。\n", *out)
		return nil
	}
	return fmt.Errorf("unknown server subcommand %q", sub)
}

// serverHealth is the container healthcheck: exit 0 when /healthz answers.
func serverHealth(e *Env, args []string) error {
	f := newFlags(e, "server health")
	url := f.String("url", "http://127.0.0.1:7340", "server base URL")
	if _, err := f.parse(args); err != nil {
		return err
	}
	c := &http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get(strings.TrimRight(*url, "/") + "/healthz")
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz: HTTP %d", resp.StatusCode)
	}
	fmt.Fprintln(e.Stdout, "ok")
	return nil
}

func readLine(r io.Reader) (string, error) {
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func serve(e *Env, h *hub.Hub, addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           h.Handler(Dashboard),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       2 * time.Minute,
		WriteTimeout:      2 * time.Minute,
		ErrorLog:          log.New(e.Stderr, "ael server: ", log.LstdFlags),
	}
	fmt.Fprintf(e.Stdout, "ael server %s 监听 http://%s\n", Version, ln.Addr())
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shut, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shut)
}
