// Package supervisor runs inside every node pod as its main process. It prepares the node's home
// once (keys Secret or the chain's init command, then the genesis), merges the configured
// settings into the config files and starts the node software, again after it stops. After an
// exit code the chain marks as a hold code (a double-sign guard, say) it writes the hold file and
// keeps the node stopped until released. The operator talks to it over HTTP on Port.
package supervisor

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"text/template"
	"time"

	"github.com/pelletier/go-toml/v2"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
)

const (
	Port        = 9900
	ConfigFile  = "/node-man/cfg/config.json"
	KeysFile    = "/node-man/keys/home.tgz"
	GenesisFile = "/node-man/genesis/genesis.json"
	holdName    = ".node-man-hold"
	initName    = ".node-man-init"
	peersName   = ".node-man-peers" // lines "name<TAB>peer", sent by the operator
)

// Config is what the operator gives one node (ConfigMap <node>-node-man).
type Config struct {
	Name          string            `json:"name"`
	Role          string            `json:"role"`
	Namespace     string            `json:"namespace"`
	Home          string            `json:"home"`
	Vars          map[string]string `json:"vars,omitempty"`
	Init          []string          `json:"init,omitempty"`
	Identity      []string          `json:"identity,omitempty"`
	Start         []string          `json:"start"`
	Genesis       *v1.Genesis       `json:"genesis,omitempty"`
	Files         []v1.File         `json:"files,omitempty"`
	HoldExitCodes []int32           `json:"holdExitCodes,omitempty"`
	Peers         *v1.Peers         `json:"peers,omitempty"`
}

// State is the supervisor's answer to GET /state.
type State struct {
	Running  bool   `json:"running"`
	Held     string `json:"held,omitempty"`
	Restarts int32  `json:"restarts"`
	LastExit *int32 `json:"lastExit,omitempty"`
	Identity string `json:"identity,omitempty"`
	// Percent of the home volume in use.
	DiskUsedPercent int `json:"diskUsedPercent"`
}

type supervisor struct {
	cfg      Config
	mu       sync.Mutex
	child    *os.Process
	restarts int32
	lastExit *int32
	identity string
	started  string // peers the running node got at its start
}

// Run supervises until ctx ends (SIGTERM), then stops the node and returns its exit code.
func Run(ctx context.Context) (int, error) {
	bz, err := os.ReadFile(ConfigFile)
	if err != nil {
		return 1, err
	}
	s := &supervisor{}
	if err := json.Unmarshal(bz, &s.cfg); err != nil {
		return 1, fmt.Errorf("%s: %w", ConfigFile, err)
	}
	if err := s.prepare(); err != nil {
		return 1, fmt.Errorf("preparing the home: %w", err)
	}
	if len(s.cfg.Identity) > 0 {
		cmd := s.command(s.cfg.Identity, "")
		cmd.Stdout = nil
		out, err := cmd.Output()
		if err != nil {
			return 1, fmt.Errorf("identity: %w", err)
		}
		s.identity = strings.TrimSpace(string(out))
	}
	srv := &http.Server{Addr: fmt.Sprintf(":%d", Port), Handler: s.api()}
	go func() { log.Println(srv.ListenAndServe()) }()
	defer srv.Close()
	return s.loop(ctx), nil
}

func (s *supervisor) loop(ctx context.Context) int {
	first := true
	for {
		if reason := s.held(); reason != "" {
			log.Printf("node-man: held (%s): not starting; release it to start", reason)
			if sleep(ctx, 10*time.Second) {
				return 0
			}
			continue
		}
		if first && s.cfg.Peers != nil {
			s.waitPeers(ctx)
		}
		first = false
		if err := s.applyFiles(); err != nil {
			log.Printf("node-man: config files: %v", err)
			if sleep(ctx, 10*time.Second) {
				return 1
			}
			continue
		}
		peers := s.peers()
		cmd := s.command(s.cfg.Start, peers)
		if err := cmd.Start(); err != nil {
			log.Printf("node-man: start: %v", err)
			if sleep(ctx, 10*time.Second) {
				return 1
			}
			continue
		}
		s.mu.Lock()
		s.child, s.started = cmd.Process, peers
		s.mu.Unlock()
		done := make(chan struct{})
		go func() {
			select {
			case <-ctx.Done():
				_ = cmd.Process.Signal(syscall.SIGTERM)
			case <-done:
			}
		}()
		_ = cmd.Wait()
		close(done)
		code := int32(cmd.ProcessState.ExitCode())
		s.mu.Lock()
		s.child, s.lastExit = nil, &code
		s.mu.Unlock()
		if ctx.Err() != nil {
			return int(code)
		}
		log.Printf("node-man: node stopped, exit code %d", code)
		if slices.Contains(s.cfg.HoldExitCodes, code) {
			s.hold(fmt.Sprintf("exit code %d", code))
		}
		s.mu.Lock()
		s.restarts++
		s.mu.Unlock()
		if sleep(ctx, 5*time.Second) {
			return int(code)
		}
	}
}

// sleep: true if ctx ended.
func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return true
	case <-time.After(d):
		return false
	}
}

func (s *supervisor) render(args []string, peers string) ([]string, error) {
	data := map[string]any{"Name": s.cfg.Name, "Role": s.cfg.Role, "Namespace": s.cfg.Namespace,
		"Home": s.cfg.Home, "Vars": s.cfg.Vars, "Peers": peers}
	out := make([]string, len(args))
	for i, a := range args {
		t, err := template.New("").Option("missingkey=error").Parse(a)
		if err != nil {
			return nil, err
		}
		var b strings.Builder
		if err := t.Execute(&b, data); err != nil {
			return nil, err
		}
		out[i] = b.String()
	}
	return out, nil
}

// command: a templated command with the node's output; a bad template runs `false`, logged.
func (s *supervisor) command(args []string, peers string) *exec.Cmd {
	r, err := s.render(args, peers)
	if err != nil || len(r) == 0 {
		log.Printf("node-man: command %q: %v", args, err)
		r = []string{"false"}
	}
	cmd := exec.Command(r[0], r[1:]...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd
}

// prepare makes the home once: from the keys Secret, else with the chain's init; then the genesis.
func (s *supervisor) prepare() error {
	home := s.cfg.Home
	if _, err := os.Stat(filepath.Join(home, initName)); err == nil {
		return nil
	}
	if _, err := os.Stat(KeysFile); err == nil {
		if err := untgz(KeysFile, home); err != nil {
			return err
		}
	} else if len(s.cfg.Init) > 0 {
		if err := s.command(s.cfg.Init, "").Run(); err != nil {
			return fmt.Errorf("init: %w", err)
		}
	}
	if g := s.cfg.Genesis; g != nil {
		dst := filepath.Join(home, g.Path)
		var err error
		switch {
		case exists(GenesisFile):
			err = copyFile(GenesisFile, dst)
		case g.URL != "":
			err = download(g.URL, dst)
		default:
			err = errors.New("genesis: no configMap or url")
		}
		if err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(home, initName), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o644)
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func untgz(src, dst string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		p := filepath.Join(dst, h.Name)
		if !strings.HasPrefix(p, filepath.Clean(dst)+string(os.PathSeparator)) {
			return fmt.Errorf("keys: bad path %q", h.Name)
		}
		switch h.Typeflag {
		case tar.TypeDir:
			err = os.MkdirAll(p, 0o700)
		case tar.TypeReg:
			err = writeFrom(tr, p, os.FileMode(h.Mode)&0o600|0o600)
		}
		if err != nil {
			return err
		}
	}
}

func writeFrom(r io.Reader, p string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func copyFile(src, dst string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	return writeFrom(f, dst, 0o644)
}

func download(url, dst string) error {
	resp, err := http.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("genesis %s: %s", url, resp.Status)
	}
	return writeFrom(resp.Body, dst, 0o644)
}

// applyFiles merges the configured TOML into the node's config files.
func (s *supervisor) applyFiles() error {
	for _, f := range s.cfg.Files {
		p := filepath.Join(s.cfg.Home, f.Path)
		cur := map[string]any{}
		if bz, err := os.ReadFile(p); err == nil {
			if err := toml.Unmarshal(bz, &cur); err != nil {
				return fmt.Errorf("%s: %w", p, err)
			}
		}
		r, err := s.render([]string{f.TOML}, "")
		if err != nil {
			return fmt.Errorf("settings for %s: %w", f.Path, err)
		}
		var add map[string]any
		if err := toml.Unmarshal([]byte(r[0]), &add); err != nil {
			return fmt.Errorf("settings for %s: %w", f.Path, err)
		}
		merge(cur, add)
		bz, err := toml.Marshal(cur)
		if err != nil {
			return err
		}
		if err := os.WriteFile(p, bz, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func merge(dst, src map[string]any) {
	for k, v := range src {
		if sm, ok := v.(map[string]any); ok {
			if dm, ok := dst[k].(map[string]any); ok {
				merge(dm, sm)
				continue
			}
		}
		dst[k] = v
	}
}

// peers: the other nodes' peer strings (file lines "name<TAB>peer", made by the operator).
func (s *supervisor) peers() string {
	if s.cfg.Peers == nil {
		return ""
	}
	return peersFrom(filepath.Join(s.cfg.Home, peersName), s.cfg.Name, firstNonEmpty(s.cfg.Peers.Separator, ","))
}

func peersFrom(file, self, sep string) string {
	bz, _ := os.ReadFile(file)
	var out []string
	for _, l := range strings.Split(string(bz), "\n") {
		name, peer, ok := strings.Cut(l, "\t")
		if ok && name != self && peer != "" {
			out = append(out, peer)
		}
	}
	return strings.Join(out, sep)
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// waitPeers: at the first start, wait (up to a minute) for other nodes to be known, so a new
// network's nodes do not all start without peers.
func (s *supervisor) waitPeers(ctx context.Context) {
	for i := 0; i < 12 && s.peers() == ""; i++ {
		log.Printf("node-man: waiting for peers")
		if sleep(ctx, 5*time.Second) {
			return
		}
	}
}

func (s *supervisor) held() string {
	bz, err := os.ReadFile(filepath.Join(s.cfg.Home, holdName))
	if err != nil {
		return ""
	}
	if r := strings.TrimSpace(string(bz)); r != "" {
		return r
	}
	return "held"
}

func (s *supervisor) hold(reason string) {
	log.Printf("node-man: holding the node: %s", reason)
	if err := os.WriteFile(filepath.Join(s.cfg.Home, holdName), []byte(reason+"\n"), 0o644); err != nil {
		log.Printf("node-man: hold file: %v", err)
	}
}

// signal stops the node: SIGTERM, then SIGKILL if it is still the running node after killAfter
// (a hung process ignores SIGTERM).
func (s *supervisor) signal() {
	s.mu.Lock()
	p := s.child
	s.mu.Unlock()
	if p == nil {
		return
	}
	_ = p.Signal(syscall.SIGTERM)
	time.AfterFunc(killAfter, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.child == p {
			log.Printf("node-man: node ignored SIGTERM for %s; killing it", killAfter)
			_ = p.Kill()
		}
	})
}

const killAfter = 30 * time.Second

// diskUsed: percent of the volume holding dir in use.
func diskUsed(dir string) int {
	var st syscall.Statfs_t
	if syscall.Statfs(dir, &st) != nil || st.Blocks == 0 {
		return 0
	}
	return int(100 - st.Bavail*100/st.Blocks)
}

func (s *supervisor) api() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /state", func(w http.ResponseWriter, _ *http.Request) {
		s.mu.Lock()
		st := State{Running: s.child != nil, Held: s.held(), Restarts: s.restarts, LastExit: s.lastExit, Identity: s.identity, DiskUsedPercent: diskUsed(s.cfg.Home)}
		s.mu.Unlock()
		_ = json.NewEncoder(w).Encode(st)
	})
	m.HandleFunc("POST /hold", func(w http.ResponseWriter, r *http.Request) {
		reason := r.URL.Query().Get("reason")
		if reason == "" {
			reason = "held"
		}
		s.hold(reason)
		s.signal()
	})
	m.HandleFunc("POST /release", func(w http.ResponseWriter, _ *http.Request) {
		if err := os.Remove(filepath.Join(s.cfg.Home, holdName)); err != nil && !os.IsNotExist(err) {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		log.Printf("node-man: released")
	})
	// the peer list; a node that started with none restarts once to get it
	m.HandleFunc("POST /peers", func(w http.ResponseWriter, r *http.Request) {
		bz, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			return
		}
		p := filepath.Join(s.cfg.Home, peersName)
		if old, _ := os.ReadFile(p); string(old) == string(bz) {
			return
		}
		if err := os.WriteFile(p, bz, 0o644); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.mu.Lock()
		none := s.child != nil && s.started == ""
		s.mu.Unlock()
		if none && s.peers() != "" {
			log.Printf("node-man: peers known now; restarting the node to use them")
			s.signal()
		}
	})
	m.HandleFunc("POST /restart", func(http.ResponseWriter, *http.Request) { s.signal() })
	return m
}
