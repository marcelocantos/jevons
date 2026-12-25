// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/marcelocantos/jevons/internal/service"
)

// mcpLiveBranch is the only branch anything is published from (AGENTS.md,
// "Pad and owner-facing work"): with several workers installing, one from a
// side branch undoes the others' landed work.
const mcpLiveBranch = "refs/heads/jevons/live"

var (
	mcpCommit     = regexp.MustCompile(`^[0-9a-f]{40}$`)
	mcpHardwareID = regexp.MustCompile(`^[A-Za-z0-9-]{4,64}$`)
	mcpJobID      = regexp.MustCompile(`^[0-9]{1,12}$`)
	// mcpExportName is an export's folder (exportLive), and says a cv job
	// is one publish started. scripts/publish.py removes only such a folder.
	mcpExportName = regexp.MustCompile(`^jevons-publish-[0-9a-f]{9}-[a-z0-9]{8,32}$`)
)

// liveCheckout is the clean jevons/live checkout and its head, or why
// there is none to publish from. It is git's own word, asked again on every
// publish; nothing the caller says names it.
func (s *mcpServer) liveCheckout() (dir, head string, err error) {
	git := func(dir string, args ...string) (string, error) {
		out, err := s.svc.run(dir, "/usr/bin/git", append([]string{"-C", dir}, args...)...)
		return strings.TrimSpace(string(out)), err
	}
	list, err := git(s.repo, "worktree", "list", "--porcelain")
	if err != nil {
		return "", "", fmt.Errorf("the jevons repo's worktrees cannot be read: %w", err)
	}
	for _, block := range strings.Split(list, "\n\n") {
		var path, branch string
		for _, line := range strings.Split(block, "\n") {
			if p, ok := strings.CutPrefix(line, "worktree "); ok {
				path = p
			}
			if b, ok := strings.CutPrefix(line, "branch "); ok {
				branch = b
			}
		}
		if branch == mcpLiveBranch && filepath.IsAbs(path) {
			dir = path
		}
	}
	if dir == "" {
		return "", "", errors.New("refused: jevons/live is not checked out anywhere; publish only from its checkout")
	}
	if current, err := git(dir, "branch", "--show-current"); err != nil || current != "jevons/live" {
		return "", "", errors.New("refused: the jevons/live checkout is on another branch now")
	}
	if dirty, err := git(dir, "status", "--porcelain"); err != nil || dirty != "" {
		return "", "", errors.New("refused: the jevons/live checkout has changes; publish only a clean jevons/live")
	}
	head, err = git(dir, "rev-parse", "HEAD")
	if err != nil {
		return "", "", err
	}
	if branchHead, err := git(dir, "rev-parse", mcpLiveBranch); err != nil || branchHead != head {
		return "", "", errors.New("refused: the jevons/live checkout is not at jevons/live's head")
	}
	return dir, head, nil
}

// exportLive checks head out afresh, in a folder of its own under
// scratch-root, and gives that folder. That is what is built: the live
// checkout's own files are not, so nothing there that git status does not
// show (an excluded file, an entry marked assume-unchanged or skip-worktree)
// reaches a build. The pinned libraries come from the live checkout's copies,
// at the commits head names, and no hook runs. It is a linked worktree and
// not an archive because the builds read their number and history from git.
func (s *mcpServer) exportLive(live, head string) (dir string, err error) {
	git := func(dir string, args ...string) (string, error) {
		out, err := s.svc.run(dir, "/usr/bin/git", append([]string{"-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}, args...)...)
		return strings.TrimSpace(string(out)), err
	}
	root, err := s.svc.run("", filepath.Join(s.home, ".local/bin/scratch-root"))
	if err != nil {
		return "", err
	}
	base := strings.TrimSpace(string(root))
	if !filepath.IsAbs(base) {
		return "", fmt.Errorf("scratch-root answered no folder (%q)", base)
	}
	dir = filepath.Join(base, "jevons-publish-"+head[:9]+"-"+strings.ToLower(rand.Text()))
	if _, err := git(s.repo, "worktree", "add", "--quiet", "--lock", "--reason", "a publish of "+head[:9]+"; its cv job removes it", "--detach", dir, head); err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			s.dropExport(dir)
		}
	}()
	tree, err := git(dir, "ls-tree", "-r", head)
	if err != nil {
		return dir, err
	}
	for _, line := range strings.Split(tree, "\n") {
		entry, path, _ := strings.Cut(line, "\t")
		pin, ok := strings.CutPrefix(entry, "160000 commit ")
		if !ok {
			continue
		}
		lib := filepath.Join(dir, path)
		if _, err := git(dir, "clone", "--quiet", "--shared", "--no-checkout", filepath.Join(live, path), lib); err != nil {
			return dir, err
		}
		if _, err := git(lib, "checkout", "--quiet", "--detach", pin); err != nil {
			return dir, fmt.Errorf("the live checkout's %s has no %s (run make deps there): %w", path, pin[:min(9, len(pin))], err)
		}
	}
	at, err := git(dir, "rev-parse", "HEAD")
	if err != nil {
		return dir, err
	}
	odd, err := git(dir, "status", "--porcelain", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return dir, err
	}
	if at != head || odd != "" {
		return dir, errors.New("refused: the fresh checkout of jevons/live is not what its commit says")
	}
	return dir, nil
}

// dropExport removes an export no job took. Only a folder exportLive named.
func (s *mcpServer) dropExport(dir string) {
	if mcpExportName.MatchString(filepath.Base(dir)) {
		_, _ = s.svc.run(s.repo, "/usr/bin/git", "-C", s.repo, "worktree", "remove", "--force", "--force", dir)
	}
}

// publish starts a cv job that runs scripts/publish.py in a fresh checkout of
// jevons/live's head (exportLive), told which commit that is. publish.py
// refuses any other, and refuses once jevons/live has moved on, as
// install-service does (install_service.live_checkout). It removes the
// checkout when it ends.
func (s *mcpServer) publish(component, hardware string) (any, error) {
	if !s.installed {
		return nil, errors.New("refused: this server answers for a lab (--home), and publish installs for the owner")
	}
	if component == "bundle" {
		component = "service" // the bundle ships inside the service
	}
	args := []string{"run", "--no-project", "scripts/publish.py", component}
	pool := "default"
	switch component {
	case "service":
		if hardware != "" {
			return nil, errors.New("the service takes no hardware_id")
		}
	case "android", "ios":
		if !mcpHardwareID.MatchString(hardware) {
			return nil, fmt.Errorf("%s needs hardware_id, the pad's ro.serialno or UDID", component)
		}
		args = append(args, "--hardware-id", hardware)
		pool = "lab"
	default:
		return nil, errors.New("component is service, bundle, android or ios")
	}
	live, head, err := s.liveCheckout()
	if err != nil {
		return nil, err
	}
	if !mcpCommit.MatchString(head) {
		return nil, fmt.Errorf("git answered no commit (%q)", head)
	}
	dir, err := s.exportLive(live, head)
	if err != nil {
		return nil, err
	}
	args = append(args, "--expect-head", head, "--remove-checkout")
	label := "publish " + component + " " + head[:9]
	cv := append([]string{"-d", "-label", label, "-pool", pool,
		"-about", "Publishes jevons/live " + head[:9] + " (" + component + ") for " + s.caller.from() + ", through jevons mcp.",
		"--", "uv"}, args...)
	out, err := s.svc.run(dir, s.cv, cv...)
	if err != nil {
		s.dropExport(dir)
		return nil, err
	}
	job := strings.TrimSpace(string(out))
	if !mcpJobID.MatchString(job) {
		return nil, fmt.Errorf("cv answered no job id (%q)", job)
	}
	return map[string]string{"job": job, "component": component, "revision": head, "state": "running",
		"next": "publish_status with this job says how it went"}, nil
}

// publishStatus says how a publish job stands. Only publish's own jobs are
// answered: a job's label and folder say it is one.
func (s *mcpServer) publishStatus(job string, wait time.Duration) (any, error) {
	if !mcpJobID.MatchString(job) {
		return nil, errors.New("job is the number publish gave")
	}
	read := func() (map[string]any, error) {
		out, err := s.svc.run("", s.cv, "-status", "-json", job)
		if err != nil {
			return nil, err
		}
		var one map[string]any
		if json.Unmarshal(out, &one) != nil {
			var list []map[string]any
			if json.Unmarshal(out, &list) != nil || len(list) != 1 {
				return nil, errors.New("cv's answer could not be read")
			}
			one = list[0]
		}
		return one, nil
	}
	got, err := read()
	if err != nil {
		return nil, err
	}
	label, _ := got["label"].(string)
	dir, _ := got["dir"].(string)
	if !strings.HasPrefix(label, "publish ") || !mcpExportName.MatchString(filepath.Base(dir)) {
		return nil, errors.New("that job is not one publish started")
	}
	deadline := time.Now().Add(wait)
	for {
		state, _ := got["state"].(string)
		if state != "running" && state != "waiting" && state != "queued" {
			break
		}
		if !time.Now().Before(deadline) {
			break
		}
		time.Sleep(2 * mcpPoll)
		if got, err = read(); err != nil {
			return nil, err
		}
	}
	answer := map[string]any{"job": job, "label": label, "state": got["state"]}
	if code, ok := got["exit_code"]; ok {
		answer["exit_code"] = code
	}
	if log, err := s.svc.run("", s.cv, "-log", job); err == nil {
		lines := strings.Split(strings.TrimRight(string(log), "\n"), "\n")
		answer["output_end"] = service.Redact(strings.Join(lines[max(0, len(lines)-30):], "\n"))
	}
	if strings.HasPrefix(label, "publish service ") && got["state"] == "done" {
		if list, err := padDevicesNow(s.root, s.svc.stepUp); err == nil {
			running := map[string]any{}
			for _, d := range list.Devices {
				running[d.Name] = d.Running
			}
			answer["pads_run"] = running
		}
	}
	return answer, nil
}
