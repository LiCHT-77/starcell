//go:build linux

package network

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

const (
	bridge   = "starcell0"
	gateway  = "10.88.0.1"
	subnet   = "10.88.0.0/16"
	nsPrefix = "starcell-"
	// The bridge holds the lowest address, the broadcast the highest.
	firstHost = 2
	lastHost  = 1<<16 - 2
)

var vethName = regexp.MustCompile(`^starcell[0-9]+$`)

// NAT puts every command in a network namespace of its own, joined to one
// bridge, and translates its address for anything it reaches outside.
type NAT struct {
	resolvConf string
	resolver   string
	mu         sync.Mutex
	used       map[int]bool
	next       int
}

func openNAT(stateDir string) (Network, error) {
	for _, bin := range []string{"ip", "iptables"} {
		if _, err := exec.LookPath(bin); err != nil {
			return nil, fmt.Errorf("network: %s not found in PATH: %w", bin, err)
		}
	}
	resolver, err := hostResolver()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, err
	}
	n := &NAT{
		resolvConf: filepath.Join(stateDir, "resolv.conf"),
		resolver:   resolver,
		used:       map[int]bool{},
		next:       firstHost,
	}
	if err := os.WriteFile(n.resolvConf, []byte("nameserver "+gateway+"\n"), 0o644); err != nil {
		return nil, err
	}
	if err := n.reclaim(); err != nil {
		return nil, err
	}
	return n, n.setup()
}

func (*NAT) Name() string { return "nat" }

func (n *NAT) ResolvConf() string { return n.resolvConf }

func (n *NAT) Attach(id string) (string, func(), error) {
	idx, err := n.allocate()
	if err != nil {
		return "", nil, err
	}
	name := nsPrefix + id
	veth := fmt.Sprintf("starcell%d", idx)
	release := func() {
		// Deleting the namespace takes the peer with it, and the host side of the
		// pair with the peer. Only a namespace that never got there leaves one.
		if run("ip", "netns", "del", name) != nil {
			run("ip", "link", "del", veth)
		}
		n.mu.Lock()
		delete(n.used, idx)
		n.mu.Unlock()
	}
	// Two batches rather than eight commands: every command here is a process,
	// and this runs on the way into every command an agent sends.
	host := []string{
		"netns add " + name,
		"link add " + veth + " type veth peer name eth0 netns " + name,
		"link set " + veth + " master " + bridge + " up",
		// Port isolation: what this command sends reaches the bridge and nothing
		// else on it, so two environments cannot see each other.
		"link set " + veth + " type bridge_slave isolated on",
	}
	inside := []string{
		fmt.Sprintf("addr add 10.88.%d.%d/16 dev eth0", idx>>8, idx&0xff),
		"link set eth0 up",
		"link set lo up",
		"route add default via " + gateway,
	}
	for _, batch := range []struct {
		args  []string
		lines []string
	}{{[]string{"-batch", "-"}, host}, {[]string{"-n", name, "-batch", "-"}, inside}} {
		if err := pipe(strings.Join(batch.lines, "\n"), "ip", batch.args...); err != nil {
			release()
			return "", nil, err
		}
	}
	return filepath.Join("/run/netns", name), release, nil
}

func (n *NAT) allocate() (int, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for range lastHost {
		idx := n.next
		if n.next++; n.next > lastHost {
			n.next = firstHost
		}
		if !n.used[idx] {
			n.used[idx] = true
			return idx, nil
		}
	}
	return 0, fmt.Errorf("network: no address left in %s", subnet)
}

func (n *NAT) setup() error {
	// The first `ip netns add` is also what turns /run/netns into a mount, and a
	// namespace added while that happens ends up under the mount instead of in
	// it: the attach reports success and nothing can open the namespace after.
	// Getting it over with here leaves no attach racing against it.
	if err := run("ip", "netns", "add", nsPrefix+"probe"); err != nil {
		return err
	}
	if err := run("ip", "netns", "del", nsPrefix+"probe"); err != nil {
		return err
	}
	if err := sysctl("net/ipv4/ip_forward", "1"); err != nil {
		return err
	}
	if err := run("ip", "link", "add", bridge, "type", "bridge"); err != nil &&
		!strings.Contains(err.Error(), "File exists") {
		return err
	}
	// Set every time: a bridge left behind by an earlier daemon may carry
	// neither the address nor the state.
	if err := run("ip", "addr", "replace", gateway+"/16", "dev", bridge); err != nil {
		return err
	}
	if err := run("ip", "link", "set", bridge, "up"); err != nil {
		return err
	}
	if net.ParseIP(n.resolver).IsLoopback() {
		if err := sysctl("net/ipv4/conf/"+bridge+"/route_localnet", "1"); err != nil {
			return err
		}
	}
	return n.rules()
}

// rules wires the bridge up: translated egress, no reach into the host itself,
// and the name resolution the environments would otherwise lose with it. They
// are removed before being written so that the order inside INPUT holds however
// an earlier daemon left the chain.
func (n *NAT) rules() error {
	dns := func(proto string) []string {
		return []string{"-i", bridge, "-p", proto, "-d", n.resolver, "--dport", "53", "-j", "ACCEPT"}
	}
	redirect := func(proto string) []string {
		return []string{"-i", bridge, "-p", proto, "-d", gateway, "--dport", "53",
			"-j", "DNAT", "--to-destination", net.JoinHostPort(n.resolver, "53")}
	}
	type rule struct {
		table, chain string
		spec         []string
	}
	// The accepts go in after the drop, which puts them above it. The one for
	// established traffic is what lets the daemon reach into an environment it
	// connected to, without letting the environment start anything itself.
	top := []rule{
		{"filter", "INPUT", []string{"-i", bridge, "-j", "DROP"}},
		{"filter", "INPUT", dns("udp")},
		{"filter", "INPUT", dns("tcp")},
		{"filter", "INPUT", []string{"-i", bridge, "-m", "conntrack",
			"--ctstate", "RELATED,ESTABLISHED", "-j", "ACCEPT"}},
	}
	rest := []rule{
		{"nat", "POSTROUTING", []string{"-s", subnet, "!", "-o", bridge, "-j", "MASQUERADE"}},
		{"nat", "PREROUTING", redirect("udp")},
		{"nat", "PREROUTING", redirect("tcp")},
		{"filter", "FORWARD", []string{"-i", bridge, "!", "-o", bridge, "-j", "ACCEPT"}},
		{"filter", "FORWARD", []string{"-o", bridge, "-m", "conntrack", "--ctstate", "RELATED,ESTABLISHED", "-j", "ACCEPT"}},
	}
	for _, r := range append(append([]rule{}, top...), rest...) {
		for iptables(r.table, "-D", r.chain, nil, r.spec) == nil {
		}
	}
	for _, r := range top {
		if err := iptables(r.table, "-I", r.chain, []string{"1"}, r.spec); err != nil {
			return err
		}
	}
	for _, r := range rest {
		if err := iptables(r.table, "-A", r.chain, nil, r.spec); err != nil {
			return err
		}
	}
	return nil
}

// reclaim clears the namespaces and the bridge ports of a daemon that was
// killed: nothing else knows their names, and the addresses they hold are the
// ones this daemon is about to hand out again. A delete that fails on something
// already gone is the end state asked for, since tearing a namespace down takes
// its port with it.
func (n *NAT) reclaim() error {
	namespaces, err := os.ReadDir("/run/netns")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, ns := range namespaces {
		path := filepath.Join("/run/netns", ns.Name())
		if strings.HasPrefix(ns.Name(), nsPrefix) {
			if err := run("ip", "netns", "del", ns.Name()); err != nil && exists(path) {
				return err
			}
		}
	}
	links, err := os.ReadDir("/sys/class/net")
	if err != nil {
		return err
	}
	for _, link := range links {
		path := filepath.Join("/sys/class/net", link.Name())
		if link.Name() != bridge && vethName.MatchString(link.Name()) {
			if err := run("ip", "link", "del", link.Name()); err != nil && exists(path) {
				return err
			}
		}
	}
	return nil
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// hostResolver is where the environments' name resolution is sent. The daemon's
// own is the only answer that keeps working wherever it runs, which on a host
// running systemd-resolved is a loopback address no other namespace can reach
// on its own.
func hostResolver() (string, error) {
	f, err := os.Open("/etc/resolv.conf")
	if err != nil {
		return "", err
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		fields := strings.Fields(s.Text())
		if len(fields) == 2 && fields[0] == "nameserver" && net.ParseIP(fields[1]) != nil {
			return fields[1], nil
		}
	}
	if err := s.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("network: no nameserver in /etc/resolv.conf to send the environments to")
}

func sysctl(key, value string) error {
	if err := os.WriteFile(filepath.Join("/proc/sys", key), []byte(value), 0); err != nil {
		return fmt.Errorf("network: sysctl %s: %w", key, err)
	}
	return nil
}

func iptables(table, op, chain string, pos, spec []string) error {
	args := append([]string{"-t", table, op, chain}, pos...)
	return run("iptables", append(args, spec...)...)
}

func run(bin string, args ...string) error { return pipe("", bin, args...) }

func pipe(stdin, bin string, args ...string) error {
	cmd := exec.Command(bin, args...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("network: %s %s: %w: %s", bin, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
