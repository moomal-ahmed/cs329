// Adapted from flant/addon-operator
// pkg/module_manager/scheduler/extenders/static/static.go (NewExtender), commit a96c960.
// Third-party pieces (deckhouse log, strcase, yaml.v3, addon-operator utils) are
// replaced by minimal stand-ins below; NewExtender itself keeps the original
// structure, including the defer f.Close() inside the loop.

package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

var mode string

// base is the directory holding the generated module directories; log lines
// print paths relative to it so output does not depend on where the input lives.
var base string

type ExtenderName string

const (
	Name ExtenderName = "Static"
)

type Extender struct {
	modulesStatus map[string]bool
}

func NewExtender(staticValuesFilePaths string) (*Extender, error) {
	result := make(map[string]bool)

	dirs := utils.SplitToPaths(staticValuesFilePaths)
	for _, dir := range dirs {
		valuesFile := filepath.Join(dir, "values.yaml")

		fileInfo, err := os.Stat(valuesFile)
		if err != nil {
			log.Warn("Couldn't stat file",
				slogString(LogKeyFile, valuesFile))

			continue
		}

		if fileInfo.IsDir() {
			log.Error("File is a directory",
				slogString(LogKeyFile, valuesFile))

			continue
		}

		f, err := os.Open(valuesFile) // RF:acquire F
		if err != nil {
			if os.IsNotExist(err) {
				log.Debug("File doesn't exist",
					slogString(LogKeyFile, valuesFile))

				continue
			}

			return nil, err
		}
		defer f.Close() // RF:defer D1 F

		m := make(map[string]interface{})

		err = yaml.NewDecoder(f).Decode(&m)
		if err != nil {
			return nil, err
		}

		for k, v := range m {
			if strings.HasSuffix(k, utils.EnabledSuffix) {
				m := strings.TrimSuffix(k, utils.EnabledSuffix)
				keb := strcase.ToKebab(m)
				result[keb] = v.(bool)
			}
		}
	}

	e := &Extender{
		modulesStatus: result,
	}

	return e, nil
}

// ---- stand-ins for addon-operator utils / pkg ----

const LogKeyFile = "file"

type utilsPkg struct{ EnabledSuffix string }

var utils = utilsPkg{EnabledSuffix: "Enabled"}

// SplitToPaths splits a colon-separated list of directories, skipping empty entries.
func (utilsPkg) SplitToPaths(dir string) []string {
	res := make([]string, 0)
	paths := strings.Split(dir, ":")
	for _, path := range paths {
		if path == "" {
			continue
		}
		res = append(res, path)
	}
	return res
}

// ---- stand-in for log/slog + deckhouse log ----

type attr struct{ key, value string }

func slogString(k, v string) attr { return attr{k, v} }

type logger struct{}

var log logger

func (logger) emit(level, msg string, a attr) {
	v := a.value
	if rel, err := filepath.Rel(base, v); err == nil {
		v = rel
	}
	fmt.Printf("log %s %q %s=%s\n", level, msg, a.key, v)
}
func (l logger) Warn(msg string, a attr)  { l.emit("warn", msg, a) }
func (l logger) Error(msg string, a attr) { l.emit("error", msg, a) }
func (l logger) Debug(msg string, a attr) { l.emit("debug", msg, a) }

// ---- stand-in for github.com/ettle/strcase ----

type strcasePkg struct{}

var strcase strcasePkg

func (strcasePkg) ToKebab(s string) string {
	var b strings.Builder
	rs := []rune(s)
	for i, r := range rs {
		if unicode.IsUpper(r) {
			if i > 0 && (unicode.IsLower(rs[i-1]) || unicode.IsDigit(rs[i-1])) {
				b.WriteByte('-')
			}
			b.WriteRune(unicode.ToLower(r))
			continue
		}
		if r == '_' || r == ' ' {
			b.WriteByte('-')
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// ---- stand-in for gopkg.in/yaml.v3 (flat "key: value" documents only) ----

type yamlPkg struct{}

var yaml yamlPkg

type yamlDecoder struct{ r io.Reader }

func (yamlPkg) NewDecoder(r io.Reader) *yamlDecoder { return &yamlDecoder{r: r} }

func (d *yamlDecoder) Decode(out *map[string]interface{}) error {
	sc := bufio.NewScanner(d.r)
	line, seen := 0, false
	for sc.Scan() {
		line++
		text := sc.Text()
		trimmed := strings.TrimSpace(text)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		seen = true
		if strings.HasPrefix(text, " ") {
			continue // nested values are ignored by this stand-in
		}
		k, v, ok := strings.Cut(trimmed, ":")
		if !ok {
			return fmt.Errorf("yaml: line %d: could not find expected ':'", line)
		}
		(*out)[strings.TrimSpace(k)] = yamlScalar(strings.TrimSpace(v))
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if !seen {
		return io.EOF // yaml.v3 reports an empty document as io.EOF
	}
	return nil
}

func yamlScalar(v string) interface{} {
	switch v {
	case "true":
		return true
	case "false":
		return false
	}
	if n, err := strconv.Atoi(v); err == nil {
		return n
	}
	return strings.Trim(v, `"'`)
}

// ---- driver ----

func writeFile(path, content string) {
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		panic(err)
	}
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	path := os.Args[1]
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	base = path + ".static"
	defer os.RemoveAll(base)
	for _, d := range []string{"a", "b", "c/values.yaml", "d"} {
		if err := os.MkdirAll(filepath.Join(base, d), 0o755); err != nil {
			panic(err)
		}
	}
	writeFile(filepath.Join(base, "a", "values.yaml"),
		"# module a\ncertManagerEnabled: true\nprometheusEnabled: false\nreplicas: 2\nlabels:\n  tier: core\n")
	dValues := filepath.Join(base, "d", "values.yaml")
	switch mode {
	case "badyaml":
		writeFile(dValues, "nodeLocalDnsEnabled true\n")
	case "empty":
		writeFile(dValues, "")
	case "nonbool":
		writeFile(dValues, "nodeLocalDnsEnabled: sometimes\n")
	case "noperm":
		writeFile(dValues, "nodeLocalDnsEnabled: true\n")
		if err := os.Chmod(dValues, 0); err != nil {
			panic(err)
		}
	default:
		writeFile(dValues, "nodeLocalDnsEnabled: true\nflantIntegrationEnabled: false\n")
	}
	dirs := []string{"a", "b", "c", "", "d"}
	var paths []string
	for _, d := range dirs {
		if d == "" {
			paths = append(paths, "")
			continue
		}
		paths = append(paths, filepath.Join(base, d))
	}

	e, err := NewExtender(strings.Join(paths, ":"))
	fmt.Println("result-error", err != nil)
	if err != nil {
		fmt.Println("error-is-eof", err == io.EOF)
	}
	if e != nil {
		keys := make([]string, 0, len(e.modulesStatus))
		for k := range e.modulesStatus {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Println("module", k, e.modulesStatus[k])
		}
	}
	fmt.Println("returned")
}
