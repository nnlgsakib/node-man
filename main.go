// node-man: run blockchain nodes on Kubernetes.
//
//	node-man operator        the controller (deploy/operator.yaml)
//	node-man supervise       a node pod's main process (started by the operator's pods)
//	node-man install <path>  copy this binary (init container of node pods)
//	node-man ui              the dashboard (deploy/ui.yaml)
//	node-man transfer-serve <dir>, transfer-pull <url> <dir> [final]
//	                         copy a node's volume to another server (the dashboard's pods)
//	node-man load-network    a new network's keys into Secrets (the dashboard's generator Job)
package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
	"github.com/nnlgsakib/node-man/internal/operator"
	"github.com/nnlgsakib/node-man/internal/relay"
	"github.com/nnlgsakib/node-man/internal/supervisor"
	"github.com/nnlgsakib/node-man/internal/transfer"
	"github.com/nnlgsakib/node-man/internal/ui"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: node-man operator|supervise|ui|install <path>|relay <listen> <target>")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "operator":
		err = runOperator()
	case "supervise":
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
		defer stop()
		var code int
		code, err = supervisor.Run(ctx)
		if err == nil {
			os.Exit(code)
		}
	case "install":
		err = install(os.Args[2])
	case "ui":
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
		defer stop()
		err = ui.Run(ctx)
	case "relay": // relay LISTEN TARGET
		err = relay.Run(os.Args[2], os.Args[3])
	case "transfer-serve":
		err = transfer.Serve(os.Args[2])
	case "transfer-pull":
		err = transfer.Pull(os.Args[2], os.Args[3], len(os.Args) > 4)
	case "load-network":
		err = ui.LoadNetwork(context.Background(), os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "node-man:", err)
		os.Exit(1)
	}
}

func runOperator() error {
	ctrl.SetLogger(zap.New())
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return err
	}
	if err := v1.AddToScheme(scheme); err != nil {
		return err
	}
	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{Scheme: scheme})
	if err != nil {
		return err
	}
	image := os.Getenv("NODE_MAN_IMAGE")
	if image == "" {
		return fmt.Errorf("NODE_MAN_IMAGE not set")
	}
	// alerts: NODE_MAN_ALERT_URL (webhook) and NODE_MAN_ALERT_BODY (template over .Text)
	alerter, err := operator.NewAlerter(os.Getenv("NODE_MAN_ALERT_URL"), os.Getenv("NODE_MAN_ALERT_BODY"))
	if err != nil {
		return err
	}
	ns := os.Getenv("POD_NAMESPACE")
	if ns == "" {
		ns = "node-man"
	}
	// uncached reader: the operator may read only its own key Secret, not list Secrets
	key, err := operator.LoadKey(context.Background(), mgr.GetClient(), mgr.GetAPIReader(), ns)
	if err != nil {
		return fmt.Errorf("operator key: %w", err)
	}
	r := &operator.Reconciler{Client: mgr.GetClient(), Image: image, HTTP: &http.Client{Timeout: 5 * time.Second},
		Alerter: alerter, Events: mgr.GetEventRecorderFor("node-man"), Key: key, Namespace: ns}
	if err := r.Setup(mgr); err != nil {
		return err
	}
	// servers down, control-plane backups, heartbeat (NODE_MAN_HEARTBEAT_URL, Secret node-man-alerts)
	if err := mgr.Add(&operator.Watcher{R: r, Reader: mgr.GetAPIReader(), Heartbeat: os.Getenv("NODE_MAN_HEARTBEAT_URL")}); err != nil {
		return err
	}
	// chain snapshots to the bucket of Secret node-man-storage (Settings), on the chains' schedules
	if st, err := operator.StoreFromEnv(); err != nil {
		return err
	} else if st != nil {
		if err := mgr.Add(&operator.Snapshotter{R: r, S: st}); err != nil {
			return err
		}
	}
	return mgr.Start(ctrl.SetupSignalHandler())
}

func install(dst string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	src, err := os.Open(self)
	if err != nil {
		return err
	}
	defer src.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, src); err != nil {
		return err
	}
	return out.Close()
}
