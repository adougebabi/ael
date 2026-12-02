package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"ael/internal/release"
)

func platform() string { return runtime.GOOS + "-" + runtime.GOARCH }

func cmdVersion(e *Env, args []string) error {
	f := newFlags(e, "version")
	check := f.Bool("check", false, "compare with the server of this checkout")
	if _, err := f.parse(args); err != nil {
		return err
	}
	out := map[string]string{"version": Version, "build": Build, "platform": platform()}
	if *check {
		if sv, err := serverVersion(e); err != nil {
			out["server_error"] = err.Error()
		} else {
			for k, v := range sv {
				out["server_"+k] = v
			}
		}
	}
	if f.json {
		return printJSON(e.Stdout, out)
	}
	fmt.Fprintf(e.Stdout, "ael %s (%s, %s)\n", Version, Build, platform())
	if *check {
		switch {
		case out["server_error"] != "":
			fmt.Fprintf(e.Stdout, "服务器：无法连接（%s）\n", out["server_error"])
		case newer(out["server_recommended_client"], Version):
			fmt.Fprintf(e.Stdout, "服务器 %s 推荐客户端 %s：运行 ael upgrade\n", out["server_server"], out["server_recommended_client"])
		default:
			fmt.Fprintf(e.Stdout, "服务器 %s，推荐客户端 %s：已是推荐版本\n", out["server_server"], out["server_recommended_client"])
		}
	}
	return nil
}

// serverVersion asks the checkout's server for its versions (no token needed).
func serverVersion(e *Env) (map[string]string, error) {
	root, err := findRoot(e.Dir)
	if err != nil {
		return nil, err
	}
	pc, err := loadProject(root)
	if err != nil {
		return nil, err
	}
	resp, err := newHTTP().Get(pc.Server + "/api/version")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	v := map[string]string{}
	return v, json.NewDecoder(resp.Body).Decode(&v)
}

func defaultProbe(path string) (string, error) {
	out, err := exec.Command(path, "version", "--json").Output()
	if err != nil {
		return "", err
	}
	var v struct{ Version string }
	if err := json.Unmarshal(out, &v); err != nil {
		return "", err
	}
	return v.Version, nil
}

// cmdUpgrade replaces this executable with a verified client package: the
// version the checkout's server recommends, an explicit --version, or the
// latest stable release. Downloads come only from the pinned signed release
// source (cosign is required to verify it); --from installs a local package
// whose file hashes are checked but whose publisher cannot be.
func cmdUpgrade(e *Env, args []string) error {
	f := newFlags(e, "upgrade")
	check := f.Bool("check", false, "only show what would be installed")
	version := f.String("version", "", "exact version to install")
	from := f.String("from", "", "local client package (ael-client-VERSION-PLATFORM.tar.gz)")
	sourceFile := f.String("source", "", "trusted release source JSON (default: the official signed releases)")
	prerelease := f.Bool("prerelease", false, "allow prereleases when choosing the latest")
	if _, err := f.parse(args); err != nil {
		return err
	}
	target, why := *version, "指定版本"
	if target == "" {
		if sv, err := serverVersion(e); err == nil && sv["recommended_client"] != "" {
			target, why = sv["recommended_client"], "服务器推荐"
		}
	}
	if target != "" && !release.ValidVersion(target) {
		return fmt.Errorf("%q is not an exact version", target)
	}
	exe := e.Executable
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return err
		}
		if exe, err = filepath.EvalSymlinks(exe); err != nil {
			return err
		}
	}
	probe := e.Probe
	if probe == nil {
		probe = defaultProbe
	}

	var archive string
	var selected *release.Selection
	stage, err := os.MkdirTemp(filepath.Dir(exe), ".ael-upgrade-")
	if err != nil {
		return fmt.Errorf("cannot write next to %s: %w", exe, err)
	}
	defer os.RemoveAll(stage)
	if *from != "" {
		archive = *from
	} else {
		source, err := release.OfficialSource()
		if *sourceFile != "" {
			source, err = release.ReadSource(*sourceFile)
		}
		if err != nil {
			return err
		}
		channel := "stable"
		if *prerelease {
			channel = "prerelease"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		sel, err := source.CheckVersion(ctx, "client", platform(), channel, target)
		if err != nil {
			return err
		}
		if !sel.Available || sel.Manifest == nil {
			return fmt.Errorf("no signed client release found for %s %s", platform(), target)
		}
		selected = &sel
		if target == "" {
			target, why = sel.Manifest.Version, "最新发行版"
		}
		if *check {
			return upgradeReport(e, f.json, target, why, "signed release, publisher verified")
		}
		if !newer(target, Version) && *version == "" {
			fmt.Fprintf(e.Stdout, "当前 %s 已不低于%s %s，无需升级。\n", Version, why, target)
			return nil
		}
		archive = filepath.Join(stage, "client.tar.gz")
		if err := source.Download(ctx, sel, archive); err != nil {
			return err
		}
	}
	files := filepath.Join(stage, "files")
	if err := os.Mkdir(files, 0o700); err != nil {
		return err
	}
	pkg, err := release.ExtractClientPackage(archive, files)
	if err != nil {
		return err
	}
	if pkg.Platform != platform() {
		return fmt.Errorf("package is for %s, this machine is %s", pkg.Platform, platform())
	}
	if target != "" && pkg.Version != target {
		return fmt.Errorf("package is version %s, wanted %s", pkg.Version, target)
	}
	trust := "signed release, publisher verified"
	if selected == nil {
		trust = "local package: file hashes checked, publisher not verified"
		if target == "" {
			target, why = pkg.Version, "本地包"
		}
	}
	if *check {
		return upgradeReport(e, f.json, pkg.Version, why, trust)
	}
	candidate := filepath.Join(files, "ael")
	if err := os.Chmod(candidate, 0o755); err != nil {
		return err
	}
	if got, err := probe(candidate); err != nil || got != pkg.Version {
		return fmt.Errorf("the new binary does not report version %s (%q, %v); nothing was replaced", pkg.Version, got, err)
	}
	previous := exe + ".previous"
	os.Remove(previous)
	if err := os.Link(exe, previous); err != nil {
		previous = ""
	}
	if err := os.Rename(candidate, exe); err != nil {
		return fmt.Errorf("replace %s: %w", exe, err)
	}
	if f.json {
		return printJSON(e.Stdout, map[string]string{"from": Version, "to": pkg.Version, "path": exe, "previous": previous, "trust": trust})
	}
	fmt.Fprintf(e.Stdout, "已从 %s 升级到 %s（%s；%s）：%s\n", Version, pkg.Version, why, trust, exe)
	if previous != "" {
		fmt.Fprintf(e.Stdout, "旧版本保留为 %s，需要时可以换回。\n", previous)
	}
	if strings.Contains(trust, "not verified") {
		fmt.Fprintln(e.Stdout, "注意：本地包无法核实发布者，只应安装你自己构建或从可信渠道取得的包。")
	}
	return nil
}

func upgradeReport(e *Env, asJSON bool, target, why, trust string) error {
	if asJSON {
		return printJSON(e.Stdout, map[string]any{"current": Version, "target": target, "reason": why, "trust": trust, "upgrade": newer(target, Version)})
	}
	if !newer(target, Version) {
		fmt.Fprintf(e.Stdout, "当前 %s；%s %s，无需升级。\n", Version, why, target)
		return nil
	}
	fmt.Fprintf(e.Stdout, "当前 %s → 可升级到 %s（%s，%s）\n", Version, target, why, trust)
	return nil
}
