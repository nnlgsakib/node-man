package ui

import (
	"context"
	"fmt"
	"net/http"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
	"github.com/nnlgsakib/node-man/internal/operator"
)

// Storage for chain snapshots (Secret node-man-storage, the operator's env): an S3 bucket.

const storageSecret = "node-man-storage"

// store: the saved storage, nil if none.
func (s *Server) store(ctx context.Context) (*operator.Store, map[string][]byte, error) {
	var sec corev1.Secret
	if err := s.c.Get(ctx, client.ObjectKey{Namespace: s.ns, Name: storageSecret}, &sec); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	d := func(i int) string { return string(sec.Data[operator.StoreEnv[i]]) }
	if d(0) == "" {
		return nil, sec.Data, nil
	}
	st, err := operator.NewStore(d(0), d(1), d(2), d(3), d(4))
	return st, sec.Data, err
}

// storage: the settings, keys left out (the access key id is shown, the secret only as set).
func (s *Server) storage(w http.ResponseWriter, r *http.Request) {
	_, d, err := s.store(r.Context())
	e := operator.StoreEnv
	reply(w, map[string]any{"endpoint": string(d[e[0]]), "bucket": string(d[e[1]]), "accessKey": string(d[e[2]]),
		"secret": len(d[e[3]]) > 0, "public": string(d[e[4]])}, err)
}

// saveStorage: an empty secret keeps the stored one. The bucket is checked (a test write) first.
func (s *Server) saveStorage(w http.ResponseWriter, r *http.Request) {
	var in struct{ Endpoint, Bucket, AccessKey, Secret, Public string }
	if !readJSON(w, r, &in) {
		return
	}
	ctx := r.Context()
	if in.Secret == "" {
		if _, d, _ := s.store(ctx); d != nil {
			in.Secret = string(d[operator.StoreEnv[3]])
		}
	}
	st, err := operator.NewStore(in.Endpoint, in.Bucket, in.AccessKey, in.Secret, in.Public)
	if err == nil {
		err = st.Check(ctx)
	}
	if err != nil {
		bad(w, "storage: "+err.Error())
		return
	}
	e := operator.StoreEnv
	_, err = s.saveEnv(ctx, storageSecret, map[string]string{e[0]: in.Endpoint, e[1]: in.Bucket, e[2]: in.AccessKey, e[3]: in.Secret, e[4]: in.Public}, e[4])
	reply(w, "ok", err)
}

// snapshot: the network's newest stored snapshot, null if none (or no storage).
func (s *Server) snapshot(w http.ResponseWriter, r *http.Request) {
	st, _, err := s.store(r.Context())
	if st == nil || err != nil {
		reply(w, nil, err)
		return
	}
	l, err := st.Latest(r.Context(), r.PathValue("ns"))
	reply(w, l, err)
}

// bootstrapOf: where a new node's data comes from: another node (its name), the newest stored
// snapshot ("stored", downloaded from the public URL, checksum checked), or nowhere ("").
func (s *Server) bootstrapOf(ctx context.Context, ns, from string) (*v1.Bootstrap, error) {
	if from != "stored" {
		if from == "" {
			return nil, nil
		}
		return &v1.Bootstrap{From: from}, nil
	}
	st, _, err := s.store(ctx)
	if err != nil || st == nil {
		return nil, fmt.Errorf("no snapshot storage set up (Settings) %v", err)
	}
	l, err := st.Latest(ctx, ns)
	if err != nil || l == nil || l.URL == "" {
		return nil, fmt.Errorf("no stored snapshot with a public URL %v", err)
	}
	return &v1.Bootstrap{URL: l.URL, SHA256: l.SHA256}, nil
}
