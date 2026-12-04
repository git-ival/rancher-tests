package main

import (
	"bufio"
	"bytes"
	"regexp"
	"strings"
)

type ownerRule struct {
	re     *regexp.Regexp
	owners []string
}

// parseCodeowners reads a GitHub CODEOWNERS file. Rules keep file order.
func parseCodeowners(data []byte) []ownerRule {
	var rules []ownerRule
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		owners := []string{}
		for _, o := range fields[1:] {
			if strings.HasPrefix(o, "#") {
				break
			}
			owners = append(owners, o)
		}
		rules = append(rules, ownerRule{re: patternRegexp(fields[0]), owners: owners})
	}
	return rules
}

// ownersFor returns the owners of the last rule matching file, like GitHub.
func ownersFor(rules []ownerRule, file string) []string {
	for i := len(rules) - 1; i >= 0; i-- {
		if rules[i].re.MatchString(file) {
			return rules[i].owners
		}
	}
	return []string{}
}

// patternRegexp converts a gitignore-style pattern to a regexp over slash paths.
// A pattern with a leading or inner slash is anchored to the root; otherwise it
// matches at any depth. A match on a directory covers everything below it.
func patternRegexp(p string) *regexp.Regexp {
	anchored := strings.Contains(strings.TrimSuffix(p, "/"), "/")
	p = strings.Trim(p, "/")
	var b strings.Builder
	b.WriteString("^")
	if !anchored {
		b.WriteString("(.*/)?")
	}
	for i := 0; i < len(p); i++ {
		switch {
		case strings.HasPrefix(p[i:], "**/"):
			b.WriteString("(.*/)?")
			i += 2
		case strings.HasPrefix(p[i:], "**"):
			b.WriteString(".*")
			i++
		case p[i] == '*':
			b.WriteString("[^/]*")
		case p[i] == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(p[i : i+1]))
		}
	}
	b.WriteString("(/.*)?$")
	return regexp.MustCompile(b.String())
}
