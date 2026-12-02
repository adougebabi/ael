package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

// client talks to the project's server with the stored token.
type client struct {
	root    string
	project *ProjectConfig
	token   string
	http    *http.Client
	notice  io.Writer // upgrade hints, printed once per process
}

var noticed bool

func connect(e *Env) (*client, error) {
	root, err := findRoot(e.Dir)
	if err != nil {
		return nil, err
	}
	pc, err := loadProject(root)
	if err != nil {
		return nil, err
	}
	token := strings.TrimSpace(e.Getenv("AEL_TOKEN"))
	if token == "" {
		creds, err := readCredentials(e)
		if err != nil {
			return nil, err
		}
		token = creds[credentialKey(pc)]
	}
	if token == "" {
		return nil, fmt.Errorf("no token for project %s on %s; run `ael login` or set AEL_TOKEN", pc.Project, pc.Server)
	}
	return &client{root: root, project: pc, token: token, http: newHTTP(), notice: e.Stderr}, nil
}

// apiError is the server's error body.
type apiError struct {
	Status  int
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *apiError) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

// do calls an API path under the project (when path starts with "/" it is
// taken from the server root).
func (c *client) do(method, path string, body, out any) error {
	u := c.project.Server
	if strings.HasPrefix(path, "/") {
		u += path
	} else {
		u += "/api/projects/" + url.PathEscape(c.project.Project) + "/" + path
	}
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, u, r)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "ael/"+Version)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if rec := resp.Header.Get("X-AEL-Recommended-Client"); c.notice != nil && !noticed && newer(rec, Version) {
		noticed = true
		fmt.Fprintf(c.notice, "ael: 服务器推荐客户端 %s，当前 %s；运行 ael upgrade 升级。\n", rec, Version)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		var wrapped struct {
			Error apiError `json:"error"`
		}
		if json.Unmarshal(raw, &wrapped) == nil && wrapped.Error.Code != "" {
			wrapped.Error.Status = resp.StatusCode
			return &wrapped.Error
		}
		return fmt.Errorf("%s %s: HTTP %d", method, path, resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func credentialsPath(e *Env) (string, error) {
	if e.ConfigDir == "" {
		return "", fmt.Errorf("no user config directory; set AEL_CONFIG_DIR")
	}
	return filepath.Join(e.ConfigDir, "credentials.json"), nil
}

func credentialKey(pc *ProjectConfig) string { return pc.Server + "#" + pc.Project }

func readCredentials(e *Env) (map[string]string, error) {
	p, err := credentialsPath(e)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	return m, nil
}

func writeCredentials(e *Env, m map[string]string) error {
	p, err := credentialsPath(e)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	raw, _ := json.MarshalIndent(m, "", "  ")
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func newHTTP() *http.Client { return &http.Client{Timeout: 2 * time.Minute} }

// newer reports whether version a is a valid semantic version above b.
func newer(a, b string) bool {
	if a == "" || !semver.IsValid("v"+a) || !semver.IsValid("v"+b) {
		return false
	}
	return semver.Compare("v"+a, "v"+b) > 0
}
