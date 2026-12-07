package operator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
	"testing"

	"github.com/minio/minio-go/v7"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
)

func TestPickSnapshotNode(t *testing.T) {
	c := &v1.Chain{Spec: v1.ChainSpec{Snapshot: &v1.Snapshot{Roles: []string{"validator", "full", "rpc"}},
		Roles: map[string]v1.Role{"validator": {Signer: true}}}}
	c.Name = "nira"
	n := func(name, role, phase string, hold bool) v1.Node {
		x := v1.Node{Spec: v1.NodeSpec{Chain: "nira", Role: role, Hold: hold}}
		x.Name, x.Status.Phase = name, phase
		return x
	}
	nodes := []v1.Node{n("v", "validator", "Running", false), n("r", "rpc", "Running", false), n("f1", "full", "Held", false), n("f2", "full", "Running", true)}
	if got := pickSnapshotNode(c, nodes); got == nil || got.Name != "r" {
		t.Fatalf("got %v, want r (validators never, held/down full nodes skipped)", got)
	}
	nodes = append(nodes, n("f3", "full", "Running", false))
	if got := pickSnapshotNode(c, nodes); got.Name != "f3" {
		t.Fatalf("got %s, want f3 (full before rpc)", got.Name)
	}
}

// TestStore needs an S3 server: NODE_MAN_TEST_S3=http://host:9000 (minioadmin keys, bucket test).
func TestStore(t *testing.T) {
	ep := os.Getenv("NODE_MAN_TEST_S3")
	if ep == "" {
		t.Skip("NODE_MAN_TEST_S3 not set")
	}
	ctx := context.Background()
	s, err := NewStore(ep, "test", "minioadmin", "minioadmin", "https://pub.example")
	if err != nil {
		t.Fatal(err)
	}
	s.c.MakeBucket(ctx, "test", minio.MakeBucketOptions{})
	if err := s.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if l, err := s.Latest(ctx, "net"); err != nil || l != nil {
		t.Fatalf("empty: %v %v", l, err)
	}
	for _, h := range []string{"100", "200", "300"} {
		if _, err := s.Save(ctx, "net", "nira", h, strings.NewReader("data "+h), 2); err != nil {
			t.Fatal(err)
		}
	}
	l, err := s.Latest(ctx, "net")
	sum := sha256.Sum256([]byte("data 300"))
	if err != nil || l.Height != "300" || l.SHA256 != hex.EncodeToString(sum[:]) || l.URL != "https://pub.example/net/300.tar.gz" || l.Size != 8 {
		t.Fatalf("latest: %+v %v", l, err)
	}
	var keys []string
	for o := range s.c.ListObjects(ctx, "test", minio.ListObjectsOptions{Prefix: "net/"}) {
		keys = append(keys, o.Key)
	}
	if strings.Join(keys, " ") != "net/200.tar.gz net/200.tar.gz.sha256 net/300.tar.gz net/300.tar.gz.sha256 net/latest.json" {
		t.Fatalf("kept: %v", keys)
	}
}
