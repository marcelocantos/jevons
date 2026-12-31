// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// sqlpipecheck inventories source-level uses of the pad/service boundary.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const baselinePath = "scripts/sqlpipe-baseline.tsv"

type inventory map[string][]int

func (i inventory) add(target, kind, file, site, detail string, line int) {
	detail = strings.NewReplacer("\t", " ", "\n", " ", "\r", " ").Replace(detail)
	key := strings.Join([]string{target, kind, file, site, detail}, "\t")
	i[key] = append(i[key], line)
}

// Scanners record what they see before ownership and exceptions are applied.
func (i inventory) record(kind, file, symbol, detail string, line int) {
	i.add("", kind, file, symbol, detail, line)
}

func words(list string) map[string]bool {
	result := make(map[string]bool)
	for _, word := range strings.Fields(list) {
		result[word] = true
	}
	return result
}

// Vendor code, tests and verification/build tools do not run in the product.
// All other files in the source languages are in scope, including new packages.
func sourceFile(file string) bool {
	for _, dir := range []string{"vendor/", "scripts/", "internal/service/testdata/", "ios/tests/", "android/app/src/test/", "android/app/src/androidTest/", "relay/tests/"} {
		if strings.HasPrefix(file, dir) {
			return false
		}
	}
	switch strings.TrimSuffix(file, filepath.Ext(file)) {
	case "ios/lab", "ios/lab_voice", "ios/lab_reader", "ios/secret_keys_lab":
		return false
	}
	base := strings.TrimSuffix(file, filepath.Ext(file))
	return !strings.HasSuffix(base, "_test") && !strings.HasSuffix(base, "_journey")
}

func git(args ...string) ([]byte, error) {
	return gitInput("", args...)
}

func gitInput(input string, args ...string) ([]byte, error) {
	var stderr bytes.Buffer
	cmd := exec.Command("git", args...)
	cmd.Stdin, cmd.Stderr = strings.NewReader(input), &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, stderr.Bytes())
	}
	return out, nil
}

func sourceFiles() ([]string, error) {
	out, err := git("ls-files", "--cached", "--others", "--exclude-standard", "--deduplicate", "-z")
	return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00"), err
}

var ddl = regexp.MustCompile(`(?i)\bCREATE\s+(?:TEMP(?:ORARY)?\s+)?TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?(?:[a-z_][a-z_0-9]*\s*\.\s*)?["\x60\[]?([a-z_][a-z_0-9]*)["\x60\]]?`)
var genericColumns = words("pk id key seq device device_id session session_id created created_at updated updated_at status kind type method action operation request reply response body args payload data params result value error")
var payloadColumns = words("method operation request reply response body args payload data params result value")
var envelopeName = regexp.MustCompile(`(?:^|_)(?:rpc|ack|acknowledgements?)(?:_|$)`)

func inspectSQL(found inventory, file, text string, line int) {
	text = sqlComments.ReplaceAllStringFunc(text, blankComment)
	for _, match := range ddl.FindAllStringSubmatchIndex(text, -1) {
		name := strings.ToLower(text[match[2]:match[3]])
		canonical := filepath.Dir(file) == "internal/service" && filepath.Ext(file) == ".sql" ||
			file == "internal/padmod/bundle/facts.luau"
		if canonical && !envelopeName.MatchString(name) {
			// The canonical schemas can declare new facts. An envelope
			// whose columns describe only transport and a payload still
			// crosses the boundary, whatever the table is called.
			s := tokenStream(tokenize(text[match[1]:], nativeLex))
			depth, column := 0, false
			domain, payload := false, false
			for i, item := range s {
				switch item.text {
				case "(":
					depth++
					column = depth == 1
				case ")":
					depth--
				case ",":
					column = depth == 1
				default:
					if depth == 1 && column {
						name := strings.ToLower(strings.Trim(item.text, "\"`[]"))
						if name != "primary" && name != "unique" && name != "check" && name != "constraint" && name != "foreign" {
							domain = domain || !genericColumns[name]
							payload = payload || payloadColumns[name]
						}
						column = false
					}
				}
				if depth <= 0 || i == 0 && item.text != "(" {
					break
				}
			}
			if domain || !payload && !strings.HasPrefix(name, "pad_request") {
				continue
			}
		}
		found.record("schema-table", file, "-", name, line+strings.Count(text[:match[2]], "\n"))
	}
}

func collect() (inventory, error) {
	files, err := sourceFiles()
	if err != nil {
		return nil, err
	}
	// The Go packages take the longest to load, so they load beside the rest.
	inGo := inventory{}
	goDone := make(chan error, 1)
	go func() { goDone <- collectGo(inGo, files) }()
	found := inventory{}
	native := map[string]string{}
	for _, file := range files {
		if !sourceFile(file) {
			continue
		}
		switch filepath.Ext(file) {
		case ".sql", ".swift", ".java", ".kt", ".kts", ".m", ".mm", ".c", ".cpp", ".cc", ".cxx",
			".h", ".hpp", ".luau", ".lua", ".js", ".mjs", ".cjs", ".ts", ".jsx", ".tsx", ".py":
		default:
			continue
		}
		data, err := os.ReadFile(file)
		if os.IsNotExist(err) {
			// A tracked file may have been removed ahead of staging.
			continue
		}
		if err != nil {
			return nil, err
		}
		if filepath.Ext(file) == ".sql" {
			inspectSQL(found, file, string(data), 1)
		} else {
			native[file] = string(data)
		}
	}
	catalogue, err := settingsCatalogue(native["internal/padmod/bundle/settings.luau"], native["internal/padmod/bundle/facts.luau"])
	if err != nil {
		return nil, err
	}
	for file, content := range native {
		if err := inspectNative(found, file, content, catalogue); err != nil {
			return nil, err
		}
	}
	if err := <-goDone; err != nil {
		return nil, err
	}
	for key, lines := range inGo {
		found[key] = append(found[key], lines...)
	}
	return found, nil
}

func (i inventory) entries() []string {
	var entries []string
	for key, sites := range i {
		for ordinal := range sites {
			entries = append(entries, key+"\t"+strconv.Itoa(ordinal+1))
		}
	}
	slices.Sort(entries)
	return entries
}

func baseline(data []byte) (map[string]int, error) {
	entries := map[string]int{}
	for j, entry := range strings.Split(string(data), "\n") {
		if entry == "" || strings.HasPrefix(entry, "#") {
			continue
		}
		if entries[entry] != 0 {
			return nil, fmt.Errorf("%s:%d: duplicate baseline entry", baselinePath, j+1)
		}
		entries[entry] = j + 1
	}
	return entries, nil
}

// censusBlob is the baseline as first published, where the replay starts.
const censusBlob = "e1448598c78b0ba3d056f3cd587138898ba58522"

// historyBase is the commit whose first-parent baseline history this checkout
// is judged against. A merge base with ref keeps that ratchet, on jevons/live
// and on every branch forked from it. No common ancestor means the checkout
// is a published import: replay its own first-parent history. Any other git
// failure still fails the check.
func historyBase(ref string) ([]byte, error) {
	base, err := git("merge-base", "HEAD", ref)
	if err == nil || ref == "HEAD" || !noCommonAncestor(err) {
		return base, err
	}
	return git("rev-parse", "HEAD")
}

func noCommonAncestor(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 1
}

// revisions reads the baseline from each commit that changed it on jevons/live
// since the census, then the one given. A side branch is one step from its
// fork: what it does on the way is its own business until it lands.
// A published import shares no ancestor with jevons/live. Its ratchet is its
// own first-parent history. Anything that does have a merge base, including
// jevons/live, still starts at that base.
func revisions(census string, current []byte) ([]revision, error) {
	ref := "refs/heads/jevons/live"
	if _, err := git("rev-parse", "--verify", ref); err != nil {
		ref = "refs/remotes/origin/jevons/live"
		if _, err := git("rev-parse", "--verify", ref); err != nil {
			// CI can check detached product revisions without a local live
			// branch. The first-parent ratchet still applies in that clone.
			ref = "HEAD"
		}
	}
	base, err := historyBase(ref)
	if err != nil {
		return nil, err
	}
	out, err := git("log", "--first-parent", "--diff-merges=first-parent", "--reverse", "--raw", "--no-abbrev",
		"--format=%H", strings.TrimSpace(string(base)), "--", baselinePath)
	if err != nil {
		return nil, err
	}
	var history []revision
	var blobs strings.Builder
	commit := ""
	for _, line := range strings.Split(string(out), "\n") {
		if !strings.HasPrefix(line, ":") {
			if line != "" {
				commit = line
			}
			continue
		}
		blob := strings.Fields(line)[3]
		if len(history) == 0 && blob != census {
			continue
		}
		history = append(history, revision{name: "commit " + commit})
		blobs.WriteString(blob + "\n")
	}
	if len(history) == 0 {
		return nil, fmt.Errorf("%s: the census is not in this branch's first-parent history, so growth cannot be checked (a shallow clone?)", baselinePath)
	}
	data, err := gitInput(blobs.String(), "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	for i := range history {
		// Each reply is "<blob> blob <size>", the content and a newline.
		header, rest, _ := bytes.Cut(data, []byte("\n"))
		fields := strings.Fields(string(header))
		if len(fields) != 3 || fields[1] != "blob" {
			return nil, fmt.Errorf("%s: %s in %s", baselinePath, header, history[i].name)
		}
		size, err := strconv.Atoi(fields[2])
		if err != nil || len(rest) <= size {
			return nil, fmt.Errorf("%s: cannot read it in %s", baselinePath, history[i].name)
		}
		history[i].data, data = rest[:size], rest[size+1:]
	}
	return append(history, revision{"this checkout", current}), nil
}

func (i inventory) differences(expected map[string]int) []string {
	var differences []string
	for key, sites := range i {
		slices.Sort(sites)
		var count int
		for ordinal := range sites {
			entry := key + "\t" + strconv.Itoa(ordinal+1)
			if expected[entry] != 0 {
				count++
				delete(expected, entry)
			}
		}
		if count != len(sites) {
			fields := strings.Split(key, "\t")
			locations := make([]string, len(sites))
			for j, line := range sites {
				locations[j] = fmt.Sprintf("%s:%d", fields[2], line)
			}
			differences = append(differences, fmt.Sprintf("%s: %d new %s site(s) among these locations (%s)", strings.Join(locations, ", "), len(sites)-count, fields[1], fields[4]))
		}
	}
	for entry, line := range expected {
		differences = append(differences, fmt.Sprintf("%s:%d: delete this stale entry: %s", baselinePath, line, entry))
	}
	slices.Sort(differences)
	return differences
}

func run() error {
	root, err := git("rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	if err := os.Chdir(strings.TrimSpace(string(root))); err != nil {
		return err
	}
	printInventory := len(os.Args) == 2 && os.Args[1] == "--inventory"
	if len(os.Args) != 1 && !printInventory {
		return fmt.Errorf("usage: sqlpipecheck [--inventory]")
	}
	raw, err := collect()
	if err != nil {
		return err
	}
	found, err := classify(raw, exceptions)
	if err != nil {
		return err
	}
	if printInventory {
		for _, entry := range found.entries() {
			fmt.Println(entry)
		}
		return nil
	}
	data, err := os.ReadFile(baselinePath)
	if err != nil {
		return err
	}
	expected, err := baseline(data)
	if err != nil {
		return err
	}
	history, err := revisions(censusBlob, data)
	if err != nil {
		return err
	}
	recensus := ownershipRecensus()
	recorded := slices.Concat(census, changes, recensus)
	count := len(expected)
	var problems []string
	for _, err := range []error{validateChanges(history, census, changes, recensus), checkGrowth(history, recorded)} {
		if err != nil {
			problems = append(problems, err.Error())
		}
	}
	if differences := found.differences(expected); len(differences) != 0 {
		problems = append(problems, "sqlpipe boundary changed:\n"+strings.Join(differences, "\n"))
		if len(problems) == 1 {
			problems = append(problems, howToChange)
		}
	}
	if len(problems) != 0 {
		return fmt.Errorf("%s", strings.Join(problems, "\n"))
	}
	fmt.Printf("sqlpipe boundary: %d outstanding source sites\n", count)
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
