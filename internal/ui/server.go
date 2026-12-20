// Package ui: node-man's dashboard (node-man ui). One admin adds servers, makes networks
// (testnet, mainnet, ...), runs their nodes and explorers, and watches resources. It acts with
// its own service account (cluster-admin: it makes namespaces, keys and server changes).
package ui

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
)

//go:embed all:web/dist
var web embed.FS

type Server struct {
	c     client.Client
	cs    *kubernetes.Clientset
	cfg   *rest.Config
	a     *auth
	ns    string // node-man's namespace
	image string // node-man's image (the network generator Job's loader)
	res   *resources
	// one transfer step at a time, never between a cancel's steps (transfer.go)
	moveMu sync.Mutex
}

func Run(ctx context.Context) error {
	cfg := ctrl.GetConfigOrDie()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return err
	}
	if err := v1.AddToScheme(scheme); err != nil {
		return err
	}
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		return err
	}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return err
	}
	ns := os.Getenv("POD_NAMESPACE")
	if ns == "" {
		ns = "node-man"
	}
	s := &Server{c: c, cs: cs, cfg: cfg, ns: ns, image: os.Getenv("NODE_MAN_IMAGE"),
		a: &auth{c: c, ns: ns, fails: map[string][]time.Time{}, used: map[int64]bool{}, open: os.Getenv("NODE_MAN_UI_NO_LOGIN") == "1"}, res: &resources{hist: map[string][]sample{}, trends: map[appID]*trend{}}}
	if err := s.a.load(ctx); err != nil {
		return err
	}
	if s.a.open {
		log.Printf("WARNING: NODE_MAN_UI_NO_LOGIN=1: no login and no password checks. For test clusters only: anyone who reaches this dashboard controls every network and can export every key")
	}
	go s.res.run(ctx, s)
	go s.res.disks(ctx, s)
	go s.tunnelLoop(ctx)
	go s.joinLoop(ctx)
	go s.transferLoop(ctx)

	api := http.NewServeMux()
	for p, h := range map[string]http.HandlerFunc{
		"GET /api/servers":                                         s.servers,
		"POST /api/servers":                                        s.addServer,
		"POST /api/servers/{name}/cordon":                          s.cordon,
		"GET /api/servers/{name}/firewall":                         s.firewall,
		"PUT /api/servers/{name}/firewall":                         s.setFirewall,
		"DELETE /api/servers/{name}":                               s.removeServer,
		"GET /api/usage":                                           s.usageAll,
		"GET /api/networks":                                        s.networks,
		"POST /api/networks":                                       s.createNetwork,
		"GET /api/networks/{ns}":                                   s.network,
		"DELETE /api/networks/{ns}":                                s.deleteNetwork,
		"PUT /api/networks/{ns}/chain":                             s.updateChain,
		"POST /api/networks/{ns}/nodes":                            s.addNode,
		"DELETE /api/networks/{ns}/nodes/{name}":                   s.deleteNode,
		"POST /api/networks/{ns}/nodes/{name}/move":                s.moveNode,
		"POST /api/networks/{ns}/nodes/{name}/transfer":            s.startTransfer,
		"DELETE /api/networks/{ns}/nodes/{name}/transfer":          s.cancelTransfer,
		"POST /api/networks/{ns}/nodes/{name}/{action}":            s.nodeAction,
		"GET /api/networks/{ns}/nodes/{name}/logs":                 s.nodeLogs,
		"GET /api/networks/{ns}/nodes/{name}":                      s.node,
		"PUT /api/networks/{ns}/nodes/{name}/spec":                 s.setNodeSpec,
		"POST /api/networks/{ns}/nodes/{name}/keys":                s.nodeKeys,
		"GET /api/networks/{ns}/nodes/{name}/join":                 s.getJoin,
		"PUT /api/networks/{ns}/nodes/{name}/join":                 s.setJoin,
		"POST /api/networks/{ns}/nodes/{name}/join/send":           s.joinSend,
		"POST /api/networks/{ns}/nodes/{name}/join/remove-key":     s.removeKey,
		"POST /api/networks/{ns}/nodes/{name}/operator-key/remove": s.removeGenesisOperator,
		"GET /api/networks/{ns}/explorer":                          s.explorer,
		"GET /api/networks/{ns}/faucet":                            s.faucet,
		"PUT /api/networks/{ns}/faucet":                            s.deployFaucet,
		"DELETE /api/networks/{ns}/faucet":                         s.deleteFaucet,
		"PUT /api/networks/{ns}/explorer":                          s.deployExplorer,
		"POST /api/networks/{ns}/explorer/restart":                 s.restartExplorer,
		"POST /api/networks/{ns}/explorer/pause":                   s.pauseExplorer,
		"GET /api/networks/{ns}/info":                              s.info,
		"GET /api/networks/{ns}/genesis":                           s.genesis,
		"POST /api/networks/{ns}/keys":                             s.exportKeys,
		"GET /api/networks/{ns}/nodes/{name}/snapshot":             s.nodeSnapshot,
		"PUT /api/networks/{ns}/domain":                            s.setDomain,
		"GET /api/networks/{ns}/dns":                               s.dns,
		"PUT /api/settings/dashboard":                              s.setDashboardHost,
		"GET /api/settings/edge":                                   s.getEdge,
		"PUT /api/settings/edge":                                   s.setEdge,
		"PUT /api/settings/edge/ip":                                s.setIPAccess,
		"GET /api/settings/edge/suggest":                           s.suggest,
		"PUT /api/settings/edge/cloudflare":                        s.connectCloudflare,
		"DELETE /api/settings/edge/cloudflare":                     s.disconnectCloudflare,
		"DELETE /api/networks/{ns}/explorer":                       s.deleteExplorer,
		"GET /api/kinds":                                           s.kinds,
		"GET /api/settings":                                        s.settings,
		"PUT /api/settings":                                        s.saveSettings,
		"GET /api/settings/alerts":                                 s.alerts,
		"GET /api/settings/storage":                                s.storage,
		"PUT /api/settings/storage":                                s.saveStorage,
		"GET /api/networks/{ns}/snapshot":                          s.snapshot,
		"GET /api/networks/{ns}/join":                              s.join,
		"PUT /api/settings/alerts":                                 s.saveAlerts,
		"POST /api/settings/alerts/test":                           s.testAlert,
		"POST /api/password":                                       s.a.password,
		"POST /api/logout":                                         s.a.logout,
	} {
		api.HandleFunc(p, h)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/state", s.a.state)
	mux.HandleFunc("POST /api/setup", s.a.setup)
	mux.HandleFunc("POST /api/setup/confirm", s.a.confirm)
	mux.HandleFunc("POST /api/login", s.a.login)
	mux.Handle("/api/", s.guard(api))
	dist, _ := fs.Sub(web, "web/dist")
	files := http.FileServerFS(dist)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if _, err := fs.Stat(dist, strings.TrimPrefix(r.URL.Path, "/")); err != nil || r.URL.Path == "/" {
			r.URL.Path = "/" // the app routes in the browser
		}
		files.ServeHTTP(w, r)
	})
	srv := &http.Server{Addr: ":8080", Handler: headers(mux), ReadHeaderTimeout: 10 * time.Second}
	go func() { <-ctx.Done(); srv.Close() }()
	if !s.a.open { // the dashboard on the server's IP in Cloudflare mode (ipAccess)
		go func() {
			if err := serveIP(ctx, headers(mux)); err != nil {
				log.Printf("https on :%d: %v", ipPort, err)
			}
		}()
		go func() {
			if err := s.ipAccess(ctx); err != nil {
				log.Printf("dashboard on the IP: %v", err)
			}
		}()
	}
	log.Printf("dashboard on :8080")
	if err := srv.ListenAndServe(); err != http.ErrServerClosed {
		return err
	}
	return nil
}

// guard: a session, and on changes the app's own header (with the SameSite cookie: no CSRF).
func (s *Server) guard(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.a.valid(r) {
			http.Error(w, "log in", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodGet && r.Header.Get("X-Node-Man") != "1" {
			http.Error(w, "missing X-Node-Man header", http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func headers(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; font-src 'self' data:")
		h.ServeHTTP(w, r)
	})
}

func reply(w http.ResponseWriter, v any, err error) {
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(v); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

func bad(w http.ResponseWriter, msg string) { http.Error(w, msg, http.StatusBadRequest) }

// stream: a long task's progress as plain text lines, flushed as they come; the last line says
// "done" or "failed: ...".
type stream struct {
	w http.ResponseWriter
	f http.Flusher
}

func newStream(w http.ResponseWriter) *stream {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Accel-Buffering", "no")
	f, _ := w.(http.Flusher)
	return &stream{w, f}
}

func (s *stream) Write(p []byte) (int, error) {
	n, err := s.w.Write(p)
	if s.f != nil {
		s.f.Flush()
	}
	return n, err
}

func (s *stream) say(format string, a ...any) { fmt.Fprintf(s, format+"\n", a...) }

func (s *stream) end(err error) {
	if err != nil {
		s.say("failed: %v", err)
		return
	}
	s.say("done")
}
