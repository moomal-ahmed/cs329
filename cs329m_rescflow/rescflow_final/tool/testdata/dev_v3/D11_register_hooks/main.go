// Adapted from flant/addon-operator pkg/module_manager/models/modules/basic.go
// (BasicModule.RegisterHooks), commit a96c960, with HooksStorage from hook_storage.go
// in the same package. RegisterHooks, registerHooks, searchModuleHooks and the
// HooksStorage methods keep the original bodies; shell/go/batch hook discovery,
// hook config parsing and the deckhouse logger are minimal stand-ins.
// In the default mode two RegisterHooks calls race (goroutines never print; the
// logger is at Info level); other modes call it sequentially.

package main

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
)

var mode string

const (
	LogKeyCount           = "count"
	LogKeyName            = "name"
	LogKeyPath            = "path"
	LogKeyHook            = "hook"
	LogKeyModule          = "module"
	LogKeyHookType        = "hook.type"
	LogKeyBindings        = "bindings"
	LogKeyConfig          = "config"
	LogKeyModuleNameSnake = "module_name"
	LogKeyHookNameSnake   = "hook_name"
	MetricKeyHook         = "hook"
	MetricKeyBinding      = "binding"
	MetricKeyModule       = "module"
	MetricKeyQueue        = "queue"
	MetricKeyKind         = "kind"
)

type BasicModule struct {
	Name         string
	Path         string
	hooks        *HooksStorage
	hasReadiness bool
	logger       *Logger
}

func (bm *BasicModule) GetName() string { return bm.Name }

// RegisterHooks searches and registers all module hooks from a filesystem or GoHook Registry
func (bm *BasicModule) RegisterHooks(logger *Logger) ([]*ModuleHook, error) {
	// Serialize whole-module registration: two concurrent ModuleRun tasks can
	// both reach this point. The loser must wait and take the fast path below
	// instead of re-publishing hooks with not-yet-set controllers.
	bm.hooks.registrationMu.Lock()         // RF:acquire L1
	defer bm.hooks.registrationMu.Unlock() // RF:defer D1 L1

	if bm.hooks.isRegistered() {
		logger.Debug("Module hooks already registered")
		return nil, nil
	}

	searchModuleHooksResult, err := bm.searchModuleHooks()
	if err != nil {
		return nil, fmt.Errorf("search module hooks failed: %w", err)
	}

	logger.Debug("Found hooks", slogInt(LogKeyCount, len(searchModuleHooksResult.Hooks)))

	if logger.GetLevel() == LevelDebug {
		for _, h := range searchModuleHooksResult.Hooks {
			logger.Debug("ModuleHook",
				slogString(LogKeyName, h.GetName()),
				slogString(LogKeyPath, h.GetPath()))
		}
	}

	logger.Debug("Register hooks")

	if err := bm.registerHooks(searchModuleHooksResult.Hooks, logger); err != nil {
		return nil, fmt.Errorf("register hooks: %w", err)
	}

	bm.hooks.setRegistered()
	bm.hasReadiness = searchModuleHooksResult.HasReadiness

	return searchModuleHooksResult.Hooks, nil
}

type searchModuleHooksResult struct {
	Hooks        []*ModuleHook
	HasReadiness bool
}

func (bm *BasicModule) searchModuleHooks() (*searchModuleHooksResult, error) {
	shellHooks, err := bm.searchModuleShellHooks()
	if err != nil {
		return nil, fmt.Errorf("search module shell hooks: %w", err)
	}

	goHooks := bm.searchModuleGoHooks()

	batchHooksResult, err := bm.searchModuleBatchHooks()
	if err != nil {
		return nil, fmt.Errorf("search module batch hooks: %w", err)
	}

	if len(shellHooks)+len(batchHooksResult.Hooks) > 0 {
		if err := bm.AssembleEnvironmentForModule(ShellHookEnvironment); err != nil {
			return nil, fmt.Errorf("assemble %q module's environment: %w", bm.GetName(), err)
		}
	}

	result := &searchModuleHooksResult{
		Hooks:        make([]*ModuleHook, 0, len(shellHooks)+len(goHooks)+len(batchHooksResult.Hooks)),
		HasReadiness: batchHooksResult.HasReadiness,
	}

	for _, sh := range shellHooks {
		mh := NewModuleHook(sh)
		result.Hooks = append(result.Hooks, mh)
	}

	for _, gh := range goHooks {
		mh := NewModuleHook(gh)
		result.Hooks = append(result.Hooks, mh)
	}

	for _, bh := range batchHooksResult.Hooks {
		mh := NewModuleHook(bh)
		result.Hooks = append(result.Hooks, mh)
	}

	sort.SliceStable(result.Hooks, func(i, j int) bool {
		return result.Hooks[i].GetPath() < result.Hooks[j].GetPath()
	})

	return result, nil
}

func (bm *BasicModule) registerHooks(hks []*ModuleHook, logger *Logger) error {
	for _, moduleHook := range hks {
		hookLogEntry := logger.With(LogKeyHook, moduleHook.GetName()).
			With("hook.type", "module")

		// TODO: we could make multierr here and return all config errors at once
		err := moduleHook.InitializeHookConfig()
		if err != nil {
			return fmt.Errorf("`%s` module hook `%s` --config invalid: %w", bm.GetName(), moduleHook.GetName(), err)
		}

		bm.logger.Debug("module hook config print", slogString(LogKeyModuleNameSnake, bm.GetName()), slogString(LogKeyHookNameSnake, moduleHook.GetName()))

		// Add hook info as log labels
		for _, kubeCfg := range moduleHook.GetHookConfig().OnKubernetesEvents {
			kubeCfg.Monitor.Metadata.LogLabels[LogKeyModule] = bm.GetName()
			kubeCfg.Monitor.Metadata.LogLabels[LogKeyHook] = moduleHook.GetName()
			kubeCfg.Monitor.Metadata.LogLabels[LogKeyHookType] = "module"

			kubeCfg.Monitor.Metadata.MetricLabels = map[string]string{
				MetricKeyHook:    moduleHook.GetName(),
				MetricKeyBinding: kubeCfg.BindingName,
				MetricKeyModule:  bm.GetName(),
				MetricKeyQueue:   kubeCfg.Queue,
				MetricKeyKind:    kubeCfg.Monitor.Kind,
			}
		}

		// register module hook in indexes
		bm.hooks.AddHook(moduleHook)

		hookLogEntry.Debug("Module hook",
			slogString(LogKeyPath, moduleHook.GetPath()),
			slogString(LogKeyBindings, moduleHook.GetConfigDescription()))
	}

	return nil
}

// ---- HooksStorage (hook_storage.go) ----

type BindingType string

// HooksStorage keep module hooks in order
type HooksStorage struct {
	registered       bool
	controllersReady bool
	// registrationMu serializes whole-module hook registration. Separate from
	// lock: registration execs hook binaries and must not hold the index lock
	// across that.
	registrationMu sync.Mutex
	lock           sync.RWMutex
	byBinding      map[BindingType][]*ModuleHook
	byName         map[string]*ModuleHook
}

func newHooksStorage() *HooksStorage {
	return &HooksStorage{
		registered: false,
		byBinding:  make(map[BindingType][]*ModuleHook),
		byName:     make(map[string]*ModuleHook),
	}
}

func (hs *HooksStorage) AddHook(hk *ModuleHook) {
	hs.lock.Lock()         // RF:acquire L2
	defer hs.lock.Unlock() // RF:defer D2 L2

	hName := hk.GetName()

	// Re-registration (e.g. ModuleRun retry after a transient failure) must
	// replace the previous object, not accumulate duplicates: a stale entry
	// keeps a nil HookController and crashes the kube-events dispatcher.
	if old, ok := hs.byName[hName]; ok {
		hs.removeHookFromBindings(old)
	}

	hs.byName[hName] = hk
	for _, binding := range hk.GetHookConfig().Bindings() {
		hs.byBinding[binding] = append(hs.byBinding[binding], hk)
	}
}

// removeHookFromBindings deletes all byBinding entries pointing to the given
// hook. Call under hs.lock.
func (hs *HooksStorage) removeHookFromBindings(hk *ModuleHook) {
	for binding, hks := range hs.byBinding {
		filtered := make([]*ModuleHook, 0, len(hks))
		for _, h := range hks {
			if h != hk {
				filtered = append(filtered, h)
			}
		}

		if len(filtered) == 0 {
			delete(hs.byBinding, binding)
		} else {
			hs.byBinding[binding] = filtered
		}
	}
}

func (hs *HooksStorage) isRegistered() bool {
	hs.lock.RLock()         // RF:acquire L2
	defer hs.lock.RUnlock() // RF:defer D3 L2

	return hs.registered
}

func (hs *HooksStorage) setRegistered() {
	hs.lock.Lock()         // RF:acquire L2
	defer hs.lock.Unlock() // RF:defer D4 L2

	hs.registered = true
}

// ---- stand-ins: hooks.ModuleHook, hook kinds, config ----

type MonitorMetadata struct {
	LogLabels    map[string]string
	MetricLabels map[string]string
}

type KubeMonitor struct {
	Kind     string
	Metadata MonitorMetadata
}

type OnKubernetesEventConfig struct {
	BindingName string
	Queue       string
	Monitor     *KubeMonitor
}

type HookConfig struct {
	bindings           []BindingType
	OnKubernetesEvents []OnKubernetesEventConfig
}

func (c *HookConfig) Bindings() []BindingType { return c.bindings }

type hookSource struct {
	name, path string
	bindings   []BindingType
	failOnce   bool
}

type ModuleHook struct {
	src    *hookSource
	config *HookConfig
}

func NewModuleHook(src *hookSource) *ModuleHook { return &ModuleHook{src: src} }
func (h *ModuleHook) GetName() string           { return h.src.name }
func (h *ModuleHook) GetPath() string           { return h.src.path }
func (h *ModuleHook) GetHookConfig() *HookConfig {
	if h.config == nil {
		return &HookConfig{}
	}
	return h.config
}

func (h *ModuleHook) GetConfigDescription() string {
	var parts []string
	for _, b := range h.GetHookConfig().Bindings() {
		parts = append(parts, string(b))
	}
	return strings.Join(parts, ",")
}

// InitializeHookConfig stands in for running the hook with --config.
func (h *ModuleHook) InitializeHookConfig() error {
	if h.src.failOnce {
		h.src.failOnce = false
		return errors.New("exit status 1")
	}
	cfg := &HookConfig{bindings: h.src.bindings}
	for _, b := range h.src.bindings {
		if b == "kubernetes" {
			cfg.OnKubernetesEvents = append(cfg.OnKubernetesEvents, OnKubernetesEventConfig{
				BindingName: "pods", Queue: "main",
				Monitor: &KubeMonitor{Kind: "Pod", Metadata: MonitorMetadata{LogLabels: map[string]string{}}},
			})
		}
	}
	h.config = cfg
	return nil
}

type batchHooksResult struct {
	Hooks        []*hookSource
	HasReadiness bool
}

var shellSources, goSources, batchSources []*hookSource

func (bm *BasicModule) searchModuleShellHooks() ([]*hookSource, error) {
	if mode == "searchfail" {
		return nil, errors.New("permission denied")
	}
	return shellSources, nil
}

func (bm *BasicModule) searchModuleGoHooks() []*hookSource { return goSources }

func (bm *BasicModule) searchModuleBatchHooks() (*batchHooksResult, error) {
	return &batchHooksResult{Hooks: batchSources, HasReadiness: len(batchSources) > 0}, nil
}

// ShellHookEnvironment / AssembleEnvironmentForModule stand in for the
// environmentmanager call; the module has no chroot environment here.
const ShellHookEnvironment = "shell-hook"

func (bm *BasicModule) AssembleEnvironmentForModule(string) error { return nil }

// ---- stand-in: deckhouse log.Logger ----

type Level int

const (
	LevelDebug Level = iota
	LevelInfo
)

type attr struct{ k, v string }

func slogString(k, v string) attr  { return attr{k, v} }
func slogInt(k string, v int) attr { return attr{k, fmt.Sprint(v)} }

type Logger struct {
	level  Level
	fields []attr
}

func (l *Logger) GetLevel() Level { return l.level }
func (l *Logger) With(k, v string) *Logger {
	return &Logger{level: l.level, fields: append(append([]attr(nil), l.fields...), attr{k, v})}
}
func (l *Logger) Debug(msg string, as ...attr) {
	if l.level > LevelDebug {
		return
	}
	line := "log debug " + fmt.Sprintf("%q", msg)
	for _, a := range append(append([]attr(nil), l.fields...), as...) {
		line += " " + a.k + "=" + a.v
	}
	fmt.Println(line)
}

// ---- driver ----

func printState(bm *BasicModule) {
	hs := bm.hooks
	hs.lock.RLock()
	defer hs.lock.RUnlock()
	fmt.Println("registered", hs.registered, "has-readiness", bm.hasReadiness)
	var names []string
	for n := range hs.byName {
		names = append(names, n)
	}
	sort.Strings(names)
	fmt.Println("by-name", strings.Join(names, ","))
	var bs []string
	for b, hks := range hs.byBinding {
		bs = append(bs, fmt.Sprintf("%s=%d", b, len(hks)))
	}
	sort.Strings(bs)
	fmt.Println("by-binding", strings.Join(bs, ","))
}

func report(call string, hks []*ModuleHook, err error) {
	var paths []string
	for _, h := range hks {
		paths = append(paths, h.GetPath())
	}
	fmt.Println(call, "hooks", len(hks), "nil", hks == nil, "err", err != nil, strings.Join(paths, ","))
	if err != nil {
		fmt.Println(call, "error", err)
	}
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	shellSources = []*hookSource{
		{name: "hooks/030-sync.sh", path: "hooks/030-sync.sh", bindings: []BindingType{"kubernetes"}},
		{name: "hooks/010-init.py", path: "hooks/010-init.py", bindings: []BindingType{"onStartup"},
			failOnce: mode == "badconfig"},
	}
	goSources = []*hookSource{
		{name: "go/cleanup", path: "go/cleanup", bindings: []BindingType{"schedule", "kubernetes"}},
	}
	batchSources = []*hookSource{
		{name: "batch/readiness", path: "batch/readiness", bindings: []BindingType{"readiness"}},
	}
	level := LevelInfo
	if mode == "debug" {
		level = LevelDebug
	}
	logger := &Logger{level: level}
	bm := &BasicModule{Name: "cert-manager", Path: "modules/cert-manager", hooks: newHooksStorage(), logger: logger}

	if mode == "" {
		var wg sync.WaitGroup
		type result struct {
			hks []*ModuleHook
			err error
		}
		results := make([]result, 2)
		for i := range results {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				hks, err := bm.RegisterHooks(logger)
				results[i] = result{hks, err}
			}(i)
		}
		wg.Wait()
		registeredCalls, fastPath := 0, 0
		for _, r := range results {
			if r.hks != nil {
				registeredCalls++
			} else if r.err == nil {
				fastPath++
			}
		}
		fmt.Println("calls-registered", registeredCalls, "calls-fast-path", fastPath)
		printState(bm)
	} else {
		hks, err := bm.RegisterHooks(logger)
		report("call1", hks, err)
		printState(bm)
		hks, err = bm.RegisterHooks(logger)
		report("call2", hks, err)
		printState(bm)
	}
	fmt.Println("returned")
}
