// Adapted from karol-broda/snitch internal/collector/collector_linux.go (parseProcNet and helpers).
package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

var mode string

type Connection struct {
	Proto     string
	IPVersion string
	State     string
	Laddr     string
	Lport     int
	Raddr     string
	Rport     int
	Inode     int64
	PID       int
	Process   string
	Cmdline   string
	Cwd       string
	UID       int
	User      string
	Interface string
}

type processInfo struct {
	pid     int
	command string
	cmdline string
	cwd     string
	uid     int
	user    string
}

// errutil.Close stand-in: close and ignore (but report) the error.
func closeQuiet(f *os.File) {
	err := f.Close()
	fmt.Println("close", filepath.Base(f.Name()), err == nil)
}

func parseProcNet(path, proto string, ipVersion int, inodeMap map[int64]*processInfo) ([]Connection, error) {
	file, err := os.Open(path)
	fmt.Println("open", filepath.Base(path), err == nil)
	if err != nil {
		return nil, err
	}
	defer closeQuiet(file)

	var connections []Connection
	scanner := bufio.NewScanner(file)

	scanner.Scan()

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		fields := strings.Fields(line)
		if len(fields) < 10 {
			continue
		}

		localAddr, localPort, err := parseHexAddr(fields[1])
		if err != nil {
			continue
		}

		remoteAddr, remotePort, err := parseHexAddr(fields[2])
		if err != nil {
			continue
		}

		stateHex := fields[3]
		state := parseState(stateHex, proto)

		inode, _ := strconv.ParseInt(fields[9], 10, 64)

		// refine udp state: if unconnected and remote is wildcard, it's listening
		if strings.HasPrefix(proto, "udp") && state == "UNCONNECTED" {
			if remoteAddr == "*" && remotePort == 0 {
				state = "LISTEN"
			}
		}

		conn := Connection{
			Proto:     proto,
			IPVersion: fmt.Sprintf("IPv%d", ipVersion),
			State:     state,
			Laddr:     localAddr,
			Lport:     localPort,
			Raddr:     remoteAddr,
			Rport:     remotePort,
			Inode:     inode,
		}

		if procInfo, exists := inodeMap[inode]; exists {
			conn.PID = procInfo.pid
			conn.Process = procInfo.command
			conn.Cmdline = procInfo.cmdline
			conn.Cwd = procInfo.cwd
			conn.UID = procInfo.uid
			conn.User = procInfo.user
		}

		conn.Interface = guessNetworkInterface(localAddr)

		connections = append(connections, conn)
	}

	return connections, scanner.Err()
}

func parseState(hexState, proto string) string {
	state, err := strconv.ParseInt(hexState, 16, 32)
	if err != nil {
		return ""
	}

	tcpStates := map[int64]string{
		0x01: "ESTABLISHED",
		0x02: "SYN_SENT",
		0x03: "SYN_RECV",
		0x04: "FIN_WAIT1",
		0x05: "FIN_WAIT2",
		0x06: "TIME_WAIT",
		0x07: "CLOSE",
		0x08: "CLOSE_WAIT",
		0x09: "LAST_ACK",
		0x0A: "LISTEN",
		0x0B: "CLOSING",
	}

	if strings.HasPrefix(proto, "tcp") {
		if s, exists := tcpStates[state]; exists {
			return s
		}
		return ""
	}

	udpStates := map[int64]string{
		0x01: "ESTABLISHED",
		0x07: "UNCONNECTED",
	}

	if s, exists := udpStates[state]; exists {
		return s
	}

	return ""
}

func parseHexAddr(hexAddr string) (string, int, error) {
	parts := strings.Split(hexAddr, ":")
	if len(parts) != 2 {
		return "", 0, fmt.Errorf("invalid address format")
	}

	hexIP := parts[0]

	port, err := strconv.ParseInt(parts[1], 16, 32)
	if err != nil {
		return "", 0, err
	}

	if len(hexIP) == 8 {
		ip1, _ := strconv.ParseInt(hexIP[6:8], 16, 32)
		ip2, _ := strconv.ParseInt(hexIP[4:6], 16, 32)
		ip3, _ := strconv.ParseInt(hexIP[2:4], 16, 32)
		ip4, _ := strconv.ParseInt(hexIP[0:2], 16, 32)
		addr := fmt.Sprintf("%d.%d.%d.%d", ip1, ip2, ip3, ip4)

		if addr == "0.0.0.0" {
			addr = "*"
		}

		return addr, int(port), nil
	} else if len(hexIP) == 32 {
		var ipv6Parts []string
		for i := 0; i < 32; i += 8 {
			word := hexIP[i : i+8]
			p1 := word[6:8] + word[4:6] + word[2:4] + word[0:2]
			ipv6Parts = append(ipv6Parts, p1)
		}

		fullAddr := strings.Join(ipv6Parts, "")
		var formatted []string
		for i := 0; i < len(fullAddr); i += 4 {
			formatted = append(formatted, fullAddr[i:i+4])
		}
		addr := strings.Join(formatted, ":")

		addr = simplifyIPv6(addr)

		if addr == "::" || addr == "0:0:0:0:0:0:0:0" {
			addr = "*"
		}

		return addr, int(port), nil
	}

	return "", 0, fmt.Errorf("unsupported address format")
}

// simplifyIPv6 stand-in: strip leading zeros of each group and collapse an all-zero address.
func simplifyIPv6(addr string) string {
	groups := strings.Split(addr, ":")
	allZero := true
	for i, g := range groups {
		g = strings.TrimLeft(strings.ToLower(g), "0")
		if g == "" {
			g = "0"
		} else {
			allZero = false
		}
		groups[i] = g
	}
	if allZero {
		return "::"
	}
	return strings.Join(groups, ":")
}

// guessNetworkInterface stand-in.
func guessNetworkInterface(addr string) string {
	switch {
	case addr == "*":
		return ""
	case strings.HasPrefix(addr, "127.") || addr == "0:0:0:0:0:0:0:1":
		return "lo"
	default:
		return "eth0"
	}
}

const tcpTable = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:0CEA 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 4242 1
   1: 0F02000A:D2B4 2E01A8C0:01BB 01 00000000:00000000 00:00000000 00000000  1000        0 5151 1
   2: short line
   3: ZZZZ:0050 00000000:0000 0A 00000000:00000000 00:00000000 00000000  0        0 99 1

`

const udp6Table = `  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000000000000000000000000000:0035 00000000000000000000000000000000:0000 07 00000000:00000000 00:00000000 00000000   101        0 7777 2
   1: 00000000000000000000000001000000:1F90 00000000000000000000000001000000:A000 01 00000000:00000000 00:00000000 00000000   101        0 8888 2
`

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	path := os.Args[1]
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	table, proto, ver := tcpTable, "tcp", 4
	if mode == "udp6" {
		table, proto, ver = udp6Table, "udp6", 6
	}
	netFile := path + ".net"
	_ = os.WriteFile(netFile, []byte(table), 0o644)
	defer os.Remove(netFile)
	if mode == "missing" {
		netFile += ".missing"
	}
	inodeMap := map[int64]*processInfo{
		4242: {pid: 10, command: "redis", cmdline: "redis-server", cwd: "/srv", uid: 1000, user: "app"},
		7777: {pid: 20, command: "dnsd", uid: 101, user: "dns"},
	}
	conns, err := parseProcNet(netFile, proto, ver, inodeMap)
	fmt.Println("parsed", len(conns), "err", err != nil)
	for _, c := range conns {
		fmt.Printf("%s %s %s %s:%d -> %s:%d inode=%d pid=%d proc=%q user=%q if=%q\n",
			c.Proto, c.IPVersion, c.State, c.Laddr, c.Lport, c.Raddr, c.Rport, c.Inode, c.PID, c.Process, c.User, c.Interface)
	}
	fmt.Println("returned")
}
