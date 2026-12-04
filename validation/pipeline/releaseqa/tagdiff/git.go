package main

import (
	"bytes"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// git runs a read-only git command against repo and returns stdout.
func git(repo string, args ...string) (string, error) {
	return gitStdin(repo, "", args...)
}

func gitStdin(repo, stdin string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", repo, "-c", "core.quotepath=off"}, args...)...)
	cmd.Stdin = strings.NewReader(stdin)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

// Commit is one commit in base..head.
type Commit struct {
	SHA         string  `json:"sha"`
	Subject     string  `json:"subject"`
	Author      string  `json:"author"`
	Date        string  `json:"date"`
	PR          *int    `json:"pr"`
	PatchID     *string `json:"patch_id"`
	DuplicateOf *string `json:"duplicate_of"`
}

var (
	squashPR = regexp.MustCompile(`\(#(\d+)\)$`)
	mergePR  = regexp.MustCompile(`^Merge pull request #(\d+) from `)
)

func parsePR(subject string) *int {
	s := strings.TrimSpace(subject)
	m := mergePR.FindStringSubmatch(s)
	if m == nil {
		m = squashPR.FindStringSubmatch(s)
	}
	if m == nil {
		return nil
	}
	n, _ := strconv.Atoi(m[1])
	return &n
}

// listCommits returns base..head oldest first (topological), with patch ids and duplicates.
func listCommits(repo, base, head string) ([]Commit, error) {
	rng := base + ".." + head
	out, err := git(repo, "log", "--topo-order", "--reverse", "--format=%H%x1f%an%x1f%cI%x1f%s%x1e", rng)
	if err != nil {
		return nil, err
	}
	patch, err := git(repo, "log", "-p", "--no-color", "--no-ext-diff", "--diff-merges=off", "--format=commit %H", rng)
	if err != nil {
		return nil, err
	}
	ids, err := gitStdin(repo, patch, "patch-id", "--stable")
	if err != nil {
		return nil, err
	}
	patchIDs := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(ids), "\n") {
		if f := strings.Fields(line); len(f) == 2 {
			patchIDs[f[1]] = f[0]
		}
	}

	commits := []Commit{}
	firstByPatch := map[string]string{}
	for _, rec := range strings.Split(out, "\x1e") {
		f := strings.Split(strings.TrimPrefix(rec, "\n"), "\x1f")
		if len(f) != 4 {
			continue
		}
		date, err := time.Parse(time.RFC3339, f[2])
		if err != nil {
			return nil, fmt.Errorf("commit %s date %q: %w", f[0], f[2], err)
		}
		c := Commit{SHA: f[0], Author: f[1], Date: date.UTC().Format(time.RFC3339), Subject: f[3], PR: parsePR(f[3])}
		if pid, ok := patchIDs[c.SHA]; ok {
			c.PatchID = &pid
			if first, seen := firstByPatch[pid]; seen {
				c.DuplicateOf = &first
			} else {
				firstByPatch[pid] = c.SHA
			}
		}
		commits = append(commits, c)
	}
	return commits, nil
}

// fileCommits maps each path to the non-merge commits in base..head that touched it, in commit order.
func fileCommits(repo, base, head string, order map[string]int) (map[string][]string, error) {
	out, err := git(repo, "log", "--format=%x1e%H", "--name-only", "--no-renames", "--diff-merges=off", base+".."+head)
	if err != nil {
		return nil, err
	}
	byPath := map[string][]string{}
	for _, rec := range strings.Split(out, "\x1e") {
		lines := strings.Split(strings.TrimSpace(rec), "\n")
		if len(lines) < 2 {
			continue
		}
		for _, p := range lines[1:] {
			if p != "" {
				byPath[p] = append(byPath[p], lines[0])
			}
		}
	}
	for p := range byPath {
		sortByOrder(byPath[p], order)
	}
	return byPath, nil
}
