// Adapted from gdamore/tcell tty/tty_plan9.go (newPlan9TTY, p9Tty.Close).
// The Plan 9 device files /dev/cons, /dev/consctl and /dev/wctl are replaced
// by ordinary files next to the input path.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
)

var mode string

// devDir stands in for /dev.
var devDir string

type p9Tty struct {
	cons    *os.File // /dev/cons (read+write)
	consctl *os.File // /dev/consctl (write "rawon"/"rawoff")
	wctl    *os.File // /dev/wctl (resize notifications)

	closed  atomic.Bool
	started bool

	wg     sync.WaitGroup
	stopCh chan struct{}
}

func dev(name string) string { return filepath.Join(devDir, name) }

func newPlan9TTY() (*p9Tty, error) {
	cons, err := os.OpenFile(dev("cons"), os.O_RDWR, 0)
	fmt.Println("open cons", err == nil)
	if err != nil {
		return nil, fmt.Errorf("open /dev/cons: %w", err)
	}
	consctl, err := os.OpenFile(dev("consctl"), os.O_WRONLY, 0)
	fmt.Println("open consctl", err == nil)
	if err != nil {
		cerr := cons.Close()
		fmt.Println("close cons", cerr == nil)
		return nil, fmt.Errorf("open /dev/consctl: %w", err)
	}
	// /dev/wctl may not exist (console without rio); best-effort.
	wctl, werr := os.OpenFile(dev("wctl"), os.O_RDWR, 0)
	fmt.Println("open wctl", werr == nil)

	t := &p9Tty{
		cons:    cons,
		consctl: consctl,
		wctl:    wctl,
		stopCh:  make(chan struct{}),
	}
	return t, nil
}

func isClosed(ch chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func (t *p9Tty) Close() error {

	if t.closed.Swap(true) {
		return nil
	}

	if t.stopCh != nil && !isClosed(t.stopCh) {
		close(t.stopCh)
	}
	_, _ = t.consctl.Write([]byte("rawoff"))

	err := t.cons.Close()
	fmt.Println("close cons", err == nil)
	err = t.consctl.Close()
	fmt.Println("close consctl", err == nil)
	if t.wctl != nil {
		err = t.wctl.Close()
		fmt.Println("close wctl", err == nil)
		t.wctl = nil
	}

	t.wg.Wait()
	return nil
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	path := os.Args[1]
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	devDir = path + ".dev"
	_ = os.MkdirAll(devDir, 0o755)
	defer os.RemoveAll(devDir)
	_ = os.WriteFile(dev("cons"), nil, 0o644)
	if mode != "noconsctl" {
		_ = os.WriteFile(dev("consctl"), nil, 0o644)
	}
	if mode != "nowctl" && mode != "noconsctl" {
		_ = os.WriteFile(dev("wctl"), nil, 0o644)
	}
	if mode == "nocons" {
		_ = os.Remove(dev("cons"))
	}

	t, err := newPlan9TTY()
	fmt.Println("tty err", err != nil)
	if err != nil {
		fmt.Println(err.Error() != "")
		fmt.Println("returned")
		return
	}
	fmt.Println("has wctl", t.wctl != nil)
	_, werr := t.cons.Write([]byte("hello"))
	fmt.Println("write cons", werr == nil)
	fmt.Println("close1", t.Close() == nil)
	fmt.Println("close2", t.Close() == nil)
	data, _ := os.ReadFile(dev("consctl"))
	fmt.Println("consctl", string(data))
	fmt.Println("returned")
}
