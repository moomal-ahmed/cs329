// Adapted from Consensys-Incorporated/gnark profile/profile.go (Profile.Stop), commit 38a87d1.
// github.com/google/pprof/profile and gnark's zerolog-based logger are replaced by
// minimal stand-ins. Start, the session worker and filterSampleTypes follow the
// original package; Stop keeps its exact create / write / explicit close sequence.

package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

var mode string

var (
	sessions       []*Profile // active sessions
	activeSessions uint32
	chCommands     = make(chan command, 10)
	onceInit       sync.Once
)

type command struct {
	p              *Profile
	pc             []string
	remove         bool
	operation      bool
	operationCount int64
	operationName  string
}

// Profile represents an active constraint system profiling session.
type Profile struct {
	// if blank, profile is not written to disk
	filePath string

	// actual pprof profile struct
	pprof pprofProfile

	chDone chan struct{}

	operationWeights map[string]int

	excludeConstraints bool
	excludeOperations  bool
}

// Option defines configuration Options for Profile.
type Option func(*Profile)

func WithPath(path string) Option {
	return func(p *Profile) {
		p.filePath = path
	}
}

func WithNoOutput() Option {
	return func(p *Profile) {
		p.filePath = ""
	}
}

func WithoutConstraints() Option {
	return func(p *Profile) {
		p.excludeConstraints = true
	}
}

func WithoutOperations() Option {
	return func(p *Profile) {
		p.excludeOperations = true
	}
}

func Start(options ...Option) *Profile {

	// start the worker first time a profiling session starts.
	onceInit.Do(func() {
		go worker()
	})

	p := Profile{
		filePath: filepath.Join(".", "gnark.pprof"),
		chDone:   make(chan struct{}),
	}
	p.pprof.SampleType = []*valueType{
		{Type: "constraints", Unit: "count"},
		{Type: "operations", Unit: "count"},
	}
	p.pprof.DefaultSampleType = "constraints"

	for _, option := range options {
		option(&p)
	}

	if p.excludeConstraints && p.excludeOperations {
		panic("profile: cannot use both WithoutConstraints and WithoutOperations options")
	}

	log := logger.Logger()
	if p.filePath == "" {
		log.Warn().Msg("gnark profiling enabled [not writing to disk]")
	} else {
		log.Info().Str("path", filepath.Base(p.filePath)).Msg("gnark profiling enabled")
	}

	// add the session to active sessions
	chCommands <- command{p: &p}
	atomic.AddUint32(&activeSessions, 1)

	return &p
}

// Stop removes the profile from active session and may write the pprof file to disk. See ProfilePath option.
func (p *Profile) Stop() {
	log := logger.Logger()

	if p.chDone == nil {
		log.Fatal().Msg("gnark profile stopped multiple times")
	}

	// ask worker routine to remove ourselves from the active sessions
	chCommands <- command{p: p, remove: true}

	// wait for worker routine to remove us.
	<-p.chDone
	p.chDone = nil

	// Apply sample type filtering based on options
	p.filterSampleTypes()

	// if filePath is set, serialize profile to disk in pprof format
	if p.filePath != "" {
		f, err := os.Create(p.filePath) // RF:acquire F
		if err != nil {
			log.Fatal().Err(err).Msg("could not create gnark profile")
		}
		if err := p.pprof.Write(f); err != nil {
			log.Error().Err(err).Msg("writing profile")
		}
		f.Close() // RF:release F
		log.Info().Str("path", filepath.Base(p.filePath)).Msg("gnark profiling disabled")
	} else {
		log.Warn().Msg("gnark profiling disabled [not writing to disk]")
	}

}

// RecordConstraint adds a sample (count 1) at the given call stack to all sessions.
func RecordConstraint(stack ...string) {
	if n := atomic.LoadUint32(&activeSessions); n == 0 {
		return
	}
	chCommands <- command{pc: stack}
}

// RecordOperation records an operation with the given name and count.
func RecordOperation(name string, count int, stack ...string) {
	if n := atomic.LoadUint32(&activeSessions); n == 0 {
		return
	}
	chCommands <- command{pc: stack, operation: true, operationCount: int64(count), operationName: name}
}

// worker owns the session list; Start/Stop/Record talk to it over chCommands.
func worker() {
	for c := range chCommands {
		if c.p != nil {
			if c.remove {
				for i := 0; i < len(sessions); i++ {
					if sessions[i] == c.p {
						sessions[i] = sessions[len(sessions)-1]
						sessions = sessions[:len(sessions)-1]
						break
					}
				}
				close(c.p.chDone)
				atomic.AddUint32(&activeSessions, ^uint32(0))
			} else {
				sessions = append(sessions, c.p)
			}
			continue
		}
		for _, p := range sessions {
			p.addSample(c)
		}
	}
}

func (p *Profile) addSample(c command) {
	key := strings.Join(c.pc, ";")
	for _, s := range p.pprof.Sample {
		if s.key == key {
			if c.operation {
				w := int64(1)
				if ww, ok := p.operationWeights[c.operationName]; ok {
					w = int64(ww)
				}
				s.Value[1] += c.operationCount * w
			} else {
				s.Value[0]++
			}
			return
		}
	}
	s := &sample{key: key, Value: []int64{0, 0}}
	if c.operation {
		s.Value[1] = c.operationCount
	} else {
		s.Value[0] = 1
	}
	p.pprof.Sample = append(p.pprof.Sample, s)
}

// filterSampleTypes modifies the pprof profile to exclude sample types based on options.
func (p *Profile) filterSampleTypes() {
	if !p.excludeConstraints && !p.excludeOperations {
		return // nothing to filter
	}

	if p.excludeOperations {
		// Keep only constraints (index 0)
		p.pprof.SampleType = []*valueType{
			{Type: "constraints", Unit: "count"},
		}
		p.pprof.DefaultSampleType = "constraints"
		for _, s := range p.pprof.Sample {
			if len(s.Value) > 0 {
				s.Value = s.Value[:1]
			}
		}
		return
	}

	// excludeConstraints is true - keep only operations (index 1)
	p.pprof.SampleType = []*valueType{
		{Type: "operations", Unit: "count"},
	}
	p.pprof.DefaultSampleType = "operations"
	for _, s := range p.pprof.Sample {
		if len(s.Value) > 1 {
			s.Value = []int64{s.Value[1]}
		} else {
			s.Value = []int64{0}
		}
	}
}

// ---- stand-in for github.com/google/pprof/profile ----

type valueType struct{ Type, Unit string }

type sample struct {
	key   string
	Value []int64
}

type pprofProfile struct {
	SampleType        []*valueType
	DefaultSampleType string
	Sample            []*sample
}

// Write serialises the profile in a small text format (the real one is gzipped protobuf).
func (pp *pprofProfile) Write(w io.Writer) error {
	var b strings.Builder
	var types []string
	for _, t := range pp.SampleType {
		types = append(types, t.Type+"/"+t.Unit)
	}
	fmt.Fprintf(&b, "sample_types %s default=%s\n", strings.Join(types, ","), pp.DefaultSampleType)
	ss := append([]*sample(nil), pp.Sample...)
	sort.Slice(ss, func(i, j int) bool { return ss[i].key < ss[j].key })
	for _, s := range ss {
		fmt.Fprintf(&b, "%v %s\n", s.Value, s.key)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// ---- stand-in for gnark/logger (zerolog-style chain) ----

type logPkg struct{}

var logger logPkg

type zlog struct{}

type event struct {
	level  string
	fields []string
}

func (logPkg) Logger() zlog { return zlog{} }

func (zlog) Info() *event  { return &event{level: "info"} }
func (zlog) Warn() *event  { return &event{level: "warn"} }
func (zlog) Error() *event { return &event{level: "error"} }
func (zlog) Fatal() *event { return &event{level: "fatal"} }

func (e *event) Str(k, v string) *event { e.fields = append(e.fields, k+"="+v); return e }
func (e *event) Err(err error) *event {
	e.fields = append(e.fields, "error="+fmt.Sprint(err != nil))
	return e
}
func (e *event) Msg(msg string) {
	line := "log " + e.level + " " + fmt.Sprintf("%q", msg)
	if len(e.fields) > 0 {
		line += " " + strings.Join(e.fields, " ")
	}
	fmt.Println(line)
	if e.level == "fatal" {
		cleanup()
		os.Exit(1)
	}
}

// ---- driver ----

var outPath string

func cleanup() {
	if outPath != "" {
		os.Remove(outPath)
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
	outPath = path + ".pprof"
	defer cleanup()

	opts := []Option{WithPath(outPath)}
	switch mode {
	case "nopath":
		opts = append(opts, WithNoOutput())
	case "noops":
		opts = append(opts, WithoutOperations())
	case "noconstraints":
		opts = append(opts, WithoutConstraints())
	case "createfail":
		opts = []Option{WithPath(filepath.Join(path+".missing-dir", "gnark.pprof"))}
	}

	p := Start(opts...)
	RecordConstraint("main", "mul")
	RecordConstraint("main", "mul")
	RecordConstraint("main", "add")
	RecordOperation("emulated.Mul", 3, "main", "mul")
	p.Stop()
	if mode == "twice" {
		p.Stop()
	}

	data, err := os.ReadFile(outPath)
	fmt.Println("written", err == nil)
	if err == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			fmt.Println("pprof", line)
		}
	}
	fmt.Println("returned")
}
