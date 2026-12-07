package operator

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
	"github.com/nnlgsakib/node-man/internal/supervisor"
)

// Off-server copies of chain data: an S3 bucket (Cloudflare R2, say). Per network (namespace)
// <ns>/<height>.tar.gz, its .sha256, and <ns>/latest.json. Public: the bucket's public URL, for
// outsiders and new nodes to download from.

type Store struct {
	c              *minio.Client
	Bucket, Public string
}

// StoreEnv: the names of Secret node-man-storage's keys (the operator reads them as env).
var StoreEnv = []string{"NODE_MAN_S3_ENDPOINT", "NODE_MAN_S3_BUCKET", "NODE_MAN_S3_ACCESS_KEY", "NODE_MAN_S3_SECRET_KEY", "NODE_MAN_S3_PUBLIC_URL"}

// NewStore: endpoint is a host (<account>.r2.cloudflarestorage.com) or an http(s) URL.
func NewStore(endpoint, bucket, key, secret, public string) (*Store, error) {
	if endpoint == "" || bucket == "" {
		return nil, errors.New("storage: endpoint and bucket needed")
	}
	secure := !strings.HasPrefix(endpoint, "http://")
	endpoint = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(endpoint, "https://"), "http://"), "/")
	c, err := minio.New(endpoint, &minio.Options{Creds: credentials.NewStaticV4(key, secret, ""), Secure: secure, Region: "auto"})
	if err != nil {
		return nil, err
	}
	return &Store{c: c, Bucket: bucket, Public: strings.TrimSuffix(public, "/")}, nil
}

// StoreFromEnv: nil when not set up.
func StoreFromEnv() (*Store, error) {
	v := make([]string, len(StoreEnv))
	for i, k := range StoreEnv {
		v[i] = os.Getenv(k)
	}
	if v[0] == "" {
		return nil, nil
	}
	return NewStore(v[0], v[1], v[2], v[3], v[4])
}

// Check: the bucket is there and the keys can write to it.
func (s *Store) Check(ctx context.Context) error {
	ok, err := s.c.BucketExists(ctx, s.Bucket)
	if err == nil && !ok {
		err = fmt.Errorf("no bucket %s", s.Bucket)
	}
	if err == nil {
		err = s.put(ctx, ".node-man-check", []byte("ok"), "text/plain")
	}
	return err
}

type Latest struct {
	Chain  string    `json:"chain"`
	Height string    `json:"height"`
	Time   time.Time `json:"time"`
	SHA256 string    `json:"sha256"`
	Size   int64     `json:"size"`
	Key    string    `json:"key"`
	URL    string    `json:"url,omitempty"`
}

// Latest: the newest snapshot of the network, nil if none.
func (s *Store) Latest(ctx context.Context, ns string) (*Latest, error) {
	o, err := s.c.GetObject(ctx, s.Bucket, ns+"/latest.json", minio.GetObjectOptions{})
	if err != nil {
		return nil, err
	}
	defer o.Close()
	var l Latest
	if err := json.NewDecoder(o).Decode(&l); err != nil {
		if minio.ToErrorResponse(err).Code == "NoSuchKey" {
			return nil, nil
		}
		return nil, err
	}
	return &l, nil
}

func (s *Store) put(ctx context.Context, key string, b []byte, typ string) error {
	_, err := s.c.PutObject(ctx, s.Bucket, key, bytes.NewReader(b), int64(len(b)), minio.PutObjectOptions{ContentType: typ})
	return err
}

// Save streams a snapshot into the store, then its checksum and latest.json, then removes all
// but the newest keep.
func (s *Store) Save(ctx context.Context, ns, chain, height string, body io.Reader, keep int) (*Latest, error) {
	l := &Latest{Chain: chain, Height: height, Time: time.Now().UTC(), Key: fmt.Sprintf("%s/%s.tar.gz", ns, height)}
	h := sha256.New()
	info, err := s.c.PutObject(ctx, s.Bucket, l.Key, io.TeeReader(body, h), -1,
		minio.PutObjectOptions{ContentType: "application/gzip", PartSize: 64 << 20}) // ponytail: 64 MiB parts, 640 GB at most
	if err != nil {
		return nil, err
	}
	l.SHA256, l.Size = hex.EncodeToString(h.Sum(nil)), info.Size
	if s.Public != "" {
		l.URL = s.Public + "/" + l.Key
	}
	if err := s.put(ctx, l.Key+".sha256", fmt.Appendf(nil, "%s  %s\n", l.SHA256, path.Base(l.Key)), "text/plain"); err != nil {
		return nil, err
	}
	b, _ := json.MarshalIndent(l, "", " ")
	if err := s.put(ctx, ns+"/latest.json", b, "application/json"); err != nil {
		return nil, err
	}
	var old []minio.ObjectInfo
	for o := range s.c.ListObjects(ctx, s.Bucket, minio.ListObjectsOptions{Prefix: ns + "/"}) {
		if o.Err != nil {
			return l, o.Err
		}
		if strings.HasSuffix(o.Key, ".tar.gz") {
			old = append(old, o)
		}
	}
	slices.SortFunc(old, func(a, b minio.ObjectInfo) int { return b.LastModified.Compare(a.LastModified) })
	for _, o := range old[min(keep, len(old)):] {
		s.c.RemoveObject(ctx, s.Bucket, o.Key, minio.RemoveObjectOptions{})
		s.c.RemoveObject(ctx, s.Bucket, o.Key+".sha256", minio.RemoveObjectOptions{})
	}
	return l, nil
}

// Snapshotter: every 10 minutes, for each chain with snapshot.every, a snapshot to the store when
// the newest is older than that. From the first running node of the snapshot roles, in their
// order (that node stops while it streams).
type Snapshotter struct {
	R      *Reconciler
	S      *Store
	failed map[string]bool
}

func (t *Snapshotter) Start(ctx context.Context) error {
	t.failed = map[string]bool{}
	tick := time.NewTicker(10 * time.Minute)
	defer tick.Stop()
	for {
		t.once(ctx, time.Now())
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

func (t *Snapshotter) once(ctx context.Context, now time.Time) {
	var cl v1.ChainList
	if err := t.R.List(ctx, &cl); err != nil {
		return
	}
	for _, c := range cl.Items {
		if c.Spec.Snapshot == nil || c.Spec.Snapshot.Every == "" {
			continue
		}
		every, err := time.ParseDuration(c.Spec.Snapshot.Every)
		if err != nil || every <= 0 {
			continue
		}
		if l, err := t.S.Latest(ctx, c.Namespace); err != nil || (l != nil && now.Sub(l.Time) < every) {
			continue
		}
		var nl v1.NodeList
		t.R.List(ctx, &nl, client.InNamespace(c.Namespace))
		n := pickSnapshotNode(&c, nl.Items)
		if n == nil {
			continue
		}
		id := c.Namespace + "/" + c.Name
		if err := t.take(ctx, &c, n); err != nil {
			log.FromContext(ctx).Error(err, "snapshot", "chain", id)
			if !t.failed[id] {
				t.R.send(ctx, fmt.Sprintf("[%s] FIRING: snapshot to storage failed: %v", id, err))
			}
			t.failed[id] = true
		} else if t.failed[id] {
			t.R.send(ctx, fmt.Sprintf("[%s] RESOLVED: snapshot to storage works again", id))
			delete(t.failed, id)
		}
	}
}

func pickSnapshotNode(c *v1.Chain, nodes []v1.Node) *v1.Node {
	for _, role := range c.Spec.Snapshot.Roles {
		if c.Spec.Roles[role].Signer {
			continue
		}
		for i, n := range nodes {
			if n.Spec.Chain == c.Name && n.Spec.Role == role && n.Status.Phase == "Running" && !n.Spec.Hold {
				return &nodes[i]
			}
		}
	}
	return nil
}

func (t *Snapshotter) take(ctx context.Context, c *v1.Chain, n *v1.Node) error {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Hour)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://%s.%s.svc:%d/snapshot", n.Name, n.Namespace, supervisor.Port), nil)
	req.Header.Set("Authorization", "Bearer "+t.R.token("snapshot", n.Namespace, c.Name))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		return fmt.Errorf("%s: %s %s", n.Name, res.Status, strings.TrimSpace(string(b)))
	}
	height := n.Status.Fields["height"]
	if height == "" {
		height = time.Now().UTC().Format("20060102-1504")
	}
	keep := c.Spec.Snapshot.Keep
	if keep == 0 {
		keep = 3
	}
	_, err = t.S.Save(ctx, n.Namespace, c.Name, height, res.Body, keep)
	return err
}

// Publish puts a file where outsiders download it; its public URL, "" without one.
func (s *Store) Publish(ctx context.Context, key string, b []byte, typ string) (string, error) {
	if s.Public == "" {
		return "", nil
	}
	return s.Public + "/" + key, s.put(ctx, key, b, typ)
}
