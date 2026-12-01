// Adapted from kenn-io/forge internal/workspace/localruntime/manager.go
// (Manager.StopWorkspace), commit 7fad08d. StopWorkspace, BeginStopping,
// EndStopping, claimInflight, releaseInflight, waitInflight, stopSession,
// stopKnownPtyOwnerSessions, knownPtyOwnerSessionKeys and the session
// snapshot/markStopRequested/stop methods keep the original bodies (fields they do
// not touch are dropped). tmux, ACP and the ptyowner runtime are stand-ins.
// StopWorkspace walks m.sessions in map order, so stand-in events and warnings are
// buffered and printed sorted after it returns.

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

var mode string

var errWorkspaceStopping = errors.New("workspace is stopping")

type SessionInfo struct {
	Key         string
	WorkspaceID string
	TmuxSession string
}

type Manager struct {
	mu               sync.Mutex
	sessions         map[string]*session
	ptyOwnerRuntime  ptyOwner
	knownSessionKeys func(context.Context, string) ([]string, error)
	stoppingWS       map[string]int
	inflightWS       map[string]int
	inflightCh       map[string]chan struct{}
}

// StopWorkspace stops every running runtime session that
// belongs to workspaceID. It is intended to be called when a
// workspace is deleted so launched processes do not survive the
// worktree they were started in. The marker it takes internally is
// released on return; callers that go on to delete the workspace's
// backing rows must hold their own BeginStopping/EndStopping pair
// across the whole destructive flow.
func (m *Manager) StopWorkspace(
	ctx context.Context,
	workspaceID string,
) {
	// 1. Mark the workspace as stopping under the manager mutex.
	//    New Launch calls that observe this marker bail
	//    out via claimInflight before spawning a process.
	m.BeginStopping(workspaceID)     // RF:acquire S
	defer m.EndStopping(workspaceID) // RF:defer D1 S

	// 2. Drain any Launch calls that passed claimInflight
	//    before the marker was set. They are mid-startSession; once
	//    they finish, their processes are in m.sessions and
	//    will be picked up by the snapshot below. Without this drain
	//    a launch in flight at step 1 can insert after the snapshot
	//    and leave a process alive for the deleted worktree.
	if err := m.waitInflight(ctx, workspaceID); err != nil {
		return
	}

	// 3. Snapshot and remove all sessions for the workspace.
	m.mu.Lock() // RF:acquire L
	stopping := make([]*session, 0)
	for key, s := range m.sessions {
		if s.snapshot().WorkspaceID == workspaceID {
			delete(m.sessions, key)
			stopping = append(stopping, s)
		}
	}
	m.mu.Unlock() // RF:release L

	for _, s := range stopping {
		if err := m.stopSession(ctx, s); err != nil {
			slog.Warn(
				"stop workspace runtime session",
				"workspace_id", workspaceID,
				"session_key", s.snapshot().Key,
				"err", err,
			)
		}
	}
	m.stopKnownPtyOwnerSessions(ctx, workspaceID, stopping)
	for _, s := range stopping {
		select {
		case <-s.done:
		case <-ctx.Done():
			return
		}
	}
}

func (m *Manager) stopSession(ctx context.Context, s *session) error {
	if s == nil {
		return nil
	}
	s.markStopRequested()
	if s.acp != nil {
		if err := s.stop(ctx); err != nil {
			return err
		}
	}
	if s.tmuxSession != "" {
		if err := m.killTmuxSession(ctx, s.tmuxSession); err != nil {
			_ = s.stop(ctx)
			return fmt.Errorf(
				"kill tmux session %q: %w", s.tmuxSession, err,
			)
		}
	}
	if s.acp != nil {
		return nil
	}
	return s.stop(ctx)
}

func (m *Manager) stopKnownPtyOwnerSessions(
	ctx context.Context,
	workspaceID string,
	stopping []*session,
) {
	if m.ptyOwnerRuntime == nil {
		return
	}
	stopped := make(map[string]struct{}, len(stopping))
	for _, s := range stopping {
		if s == nil {
			continue
		}
		stopped[s.snapshot().Key] = struct{}{}
	}
	for _, key := range m.knownPtyOwnerSessionKeys(workspaceID) {
		if _, ok := stopped[key]; ok {
			continue
		}
		if err := m.ptyOwnerRuntime.Stop(ctx, key); err != nil {
			slog.Warn(
				"stop stored ptyowner runtime session",
				"workspace_id", workspaceID,
				"session_key", key,
				"err", err,
			)
		}
	}
}

func (m *Manager) knownPtyOwnerSessionKeys(workspaceID string) []string {
	m.mu.Lock()
	knownSessionKeys := m.knownSessionKeys
	m.mu.Unlock()

	var keys []string
	if knownSessionKeys != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		stored, err := knownSessionKeys(ctx, workspaceID)
		cancel()
		if err != nil {
			slog.Warn(
				"list stored ptyowner runtime sessions",
				"workspace_id", workspaceID,
				"err", err,
			)
		}
		keys = append(keys, stored...)
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

// BeginStopping holds the stopping marker for workspaceID without
// running StopWorkspace. Must be paired with EndStopping.
func (m *Manager) BeginStopping(workspaceID string) {
	m.mu.Lock()
	m.stoppingWS[workspaceID]++
	m.mu.Unlock()
}

// EndStopping releases a marker held by BeginStopping. Decrementing
// to zero unblocks new launches for the workspace.
func (m *Manager) EndStopping(workspaceID string) {
	m.mu.Lock()
	m.stoppingWS[workspaceID]--
	if m.stoppingWS[workspaceID] <= 0 {
		delete(m.stoppingWS, workspaceID)
	}
	m.mu.Unlock()
}

// claimInflight registers a starting Launch so a
// concurrent StopWorkspace can wait for it to finish inserting
// before snapshotting. Rejects if the workspace is already being
// stopped.
func (m *Manager) claimInflight(workspaceID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stoppingWS[workspaceID] > 0 {
		return errWorkspaceStopping
	}
	m.inflightWS[workspaceID]++
	return nil
}

func (m *Manager) releaseInflight(workspaceID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.inflightWS[workspaceID]--
	if m.inflightWS[workspaceID] <= 0 {
		delete(m.inflightWS, workspaceID)
		if ch, ok := m.inflightCh[workspaceID]; ok {
			close(ch)
			delete(m.inflightCh, workspaceID)
		}
	}
}

// waitInflight blocks until every claimInflight for workspaceID
// that completed before this call has been released. New claims
// are rejected by the stoppingWS marker the caller already holds.
func (m *Manager) waitInflight(
	ctx context.Context,
	workspaceID string,
) error {
	m.mu.Lock()
	if m.inflightWS[workspaceID] == 0 {
		m.mu.Unlock()
		return nil
	}
	ch, ok := m.inflightCh[workspaceID]
	if !ok {
		ch = make(chan struct{})
		m.inflightCh[workspaceID] = ch
	}
	m.mu.Unlock()
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ---- session ----

type lifecycle interface {
	Stop(ctx context.Context) error
}

type session struct {
	mu              sync.Mutex
	lifecycleMu     sync.Mutex
	info            SessionInfo
	tmuxSession     string
	acp             *acpClient
	done            chan struct{}
	stopRequested   bool
	lifecycle       lifecycle
	lifecycleClosed bool
}

func (s *session) snapshot() SessionInfo {
	s.mu.Lock()
	defer s.mu.Unlock()

	info := s.info
	info.TmuxSession = s.tmuxSession
	return info
}

func (s *session) markStopRequested() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopRequested = true
}

func (s *session) stop(ctx context.Context) error {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()

	s.mu.Lock()
	if s.lifecycleClosed {
		s.mu.Unlock()
		return nil
	}
	lifecycle := s.lifecycle
	s.mu.Unlock()

	if lifecycle != nil {
		if err := lifecycle.Stop(ctx); err != nil {
			return err
		}
	}

	s.mu.Lock()
	s.lifecycleClosed = true
	s.mu.Unlock()
	return nil
}

// ---- stand-ins: process lifecycle, ACP, tmux, ptyowner runtime, slog ----

type acpClient struct{}

var events struct {
	mu    sync.Mutex
	lines []string
}

func event(format string, a ...any) {
	events.mu.Lock()
	defer events.mu.Unlock()
	events.lines = append(events.lines, fmt.Sprintf(format, a...))
}

type logPkg struct{}

var slog logPkg

func (logPkg) Warn(msg string, kv ...any) {
	var parts []string
	for i := 0; i+1 < len(kv); i += 2 {
		v := kv[i+1]
		if err, ok := v.(error); ok {
			v = err.Error()
		}
		parts = append(parts, fmt.Sprintf("%v=%v", kv[i], v))
	}
	event("warn %q %s", msg, strings.Join(parts, " "))
}

// procLifecycle stops the session's process; the process exiting closes done.
type procLifecycle struct {
	s      *session
	hang   bool
	cancel context.CancelFunc
}

func (p *procLifecycle) Stop(context.Context) error {
	event("process stop %s", p.s.info.Key)
	if p.hang {
		// the process ignores the signal; the caller's context expires instead
		p.cancel()
		return nil
	}
	close(p.s.done)
	return nil
}

func (m *Manager) killTmuxSession(_ context.Context, name string) error {
	event("tmux kill %s", name)
	if mode == "tmuxfail" {
		return errors.New("no server running")
	}
	return nil
}

type ptyOwner interface {
	Stop(ctx context.Context, key string) error
}

type fakePtyOwner struct{}

func (fakePtyOwner) Stop(_ context.Context, key string) error {
	event("ptyowner stop %s", key)
	if strings.HasSuffix(key, "/gone") {
		return errors.New("not found")
	}
	return nil
}

// ---- driver ----

func newManager() *Manager {
	return &Manager{
		sessions:   map[string]*session{},
		stoppingWS: map[string]int{},
		inflightWS: map[string]int{},
		inflightCh: map[string]chan struct{}{},
	}
}

func (m *Manager) addSession(ws, name, tmux string, acp bool, cancel context.CancelFunc) *session {
	s := &session{info: SessionInfo{Key: ws + "/" + name, WorkspaceID: ws}, tmuxSession: tmux, done: make(chan struct{})}
	if acp {
		s.acp = &acpClient{}
	}
	s.lifecycle = &procLifecycle{s: s, hang: mode == "hang" && name == "agent", cancel: cancel}
	m.mu.Lock()
	m.sessions[s.info.Key] = s
	m.mu.Unlock()
	return s
}

func isClosed(ch chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newManager()
	all := []*session{
		m.addSession("ws1", "shell", "forge-ws1-shell", false, cancel),
		m.addSession("ws1", "agent", "", true, cancel),
		m.addSession("ws2", "shell", "forge-ws2-shell", false, cancel),
	}
	if mode == "ptyowner" {
		m.ptyOwnerRuntime = fakePtyOwner{}
		m.knownSessionKeys = func(context.Context, string) ([]string, error) {
			return []string{"ws1/stored", "ws1/shell", "ws1/gone", "ws1/stored"}, nil
		}
	}

	var wg sync.WaitGroup
	var late *session
	switch mode {
	case "inflight":
		// a Launch has passed claimInflight; it inserts its session, then releases
		fmt.Println("claim", m.claimInflight("ws1") == nil)
		wg.Add(1)
		go func() {
			defer wg.Done()
			late = m.addSession("ws1", "late", "", false, cancel)
			m.releaseInflight("ws1")
		}()
	case "cancel":
		fmt.Println("claim", m.claimInflight("ws1") == nil)
		cancel()
	}

	m.StopWorkspace(ctx, "ws1")
	wg.Wait()

	if late != nil {
		all = append(all, late)
	}

	sort.Strings(events.lines)
	for _, l := range events.lines {
		fmt.Println(l)
	}
	m.mu.Lock()
	var remaining []string
	for k := range m.sessions {
		remaining = append(remaining, k)
	}
	sort.Strings(remaining)
	fmt.Println("remaining", strings.Join(remaining, ","))
	fmt.Println("stopping-markers", len(m.stoppingWS), "inflight", len(m.inflightWS))
	m.mu.Unlock()
	for _, s := range all {
		s.mu.Lock()
		fmt.Println("session", s.info.Key, "stop-requested", s.stopRequested, "closed", s.lifecycleClosed, "done", isClosed(s.done))
		s.mu.Unlock()
	}
	fmt.Println("returned")
}
