package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
)

// The join checklist: funded means the bond plus a fee reserve; the chain's refusal shows; a
// registered node is never sent again.
func TestJoinState(t *testing.T) {
	balance, refuse := "0x7a183", "" // 500099: one short of 100 + 500000 × 1
	rpc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Method string }
		json.NewDecoder(r.Body).Decode(&in)
		res := map[string]any{"eth_chainId": "0x2", "eth_getBalance": balance, "eth_gasPrice": "0x1", "eth_estimateGas": "0x5208"}[in.Method]
		if in.Method == "eth_estimateGas" && refuse != "" {
			json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": refuse}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"result": res})
	}))
	defer rpc.Close()
	nodeURL = func(string, string, int32) string { return rpc.URL }
	sch := runtime.NewScheme()
	clientgoscheme.AddToScheme(sch)
	v1.AddToScheme(sch)
	synced := map[string]string{"catchingUp": "false", "height": "9"}
	rpc0 := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "rpc0", Namespace: "net"}, Spec: v1.NodeSpec{Chain: "net", Role: "rpc"},
		Status: v1.NodeStatus{Phase: "Running", Fields: synced}}
	val := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "val9", Namespace: "net"}, Spec: v1.NodeSpec{Chain: "net", Role: "validator"},
		Status: v1.NodeStatus{Phase: "Running", Fields: synced}}
	k, err := loadKind("nira")
	if err != nil {
		t.Fatal(err)
	}
	c := k.Chain.DeepCopy()
	c.Name, c.Namespace = "net", "net"
	s := &Server{c: fake.NewClientBuilder().WithScheme(sch).WithObjects(c, rpc0, val).Build()}
	jc := &joinCtx{n: val, c: c, k: k, j: k.Net.Join,
		rec: joinRec{Operator: "0x00000000000000000000000000000000000000aa", Keep: true, Tx: &regTx{To: "0x00000000000000000000000000000000000000bb", Value: "100", Data: "0x01"}}}
	o := s.joinState(t.Context(), jc)
	if o.Funded || o.Need != "500100" || o.ready() {
		t.Fatalf("one short: %+v", o)
	}
	balance = "0x7a184"
	if o = s.joinState(t.Context(), jc); !o.Funded || !o.ready() {
		t.Fatalf("funded: %+v", o)
	}
	refuse = "execution reverted: ErrOperatorExists"
	if o = s.joinState(t.Context(), jc); o.ready() || o.Problem != "the chain refuses it: "+refuse {
		t.Fatalf("refused: %+v", o)
	}
	refuse, val.Status.Fields = "", map[string]string{"catchingUp": "false", "validatorStatus": "pending"}
	if o = s.joinState(t.Context(), jc); o.ready() || o.Status != "pending" {
		t.Fatalf("registered: %+v", o)
	}
}

// A kept operator key (maybe holding a bond) is never replaced, even when its Node was deleted
// and made again under the same name.
func TestKeptKeyStays(t *testing.T) {
	sch := runtime.NewScheme()
	clientgoscheme.AddToScheme(sch)
	v1.AddToScheme(sch)
	k, _ := loadKind("nira")
	c := k.Chain.DeepCopy()
	c.Name, c.Namespace = "net", "net"
	old := strings.Repeat("a", 64)
	sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "val9-operator", Namespace: "net"}, Data: map[string][]byte{"key": []byte(old)}}
	val := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "val9", Namespace: "net"}, Spec: v1.NodeSpec{Chain: "net", Role: "validator"}}
	cl := fake.NewClientBuilder().WithScheme(sch).WithObjects(c, val, sec).Build()
	s := &Server{c: cl}
	r := httptest.NewRequest("PUT", "/", strings.NewReader(`{"Keep":"import","Key":"`+strings.Repeat("b", 64)+`"}`))
	r.SetPathValue("ns", "net")
	r.SetPathValue("name", "val9")
	w := httptest.NewRecorder()
	s.setJoin(w, r)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "already keeps") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	cl.Get(t.Context(), client.ObjectKeyFromObject(sec), sec)
	if string(sec.Data["key"]) != old {
		t.Fatal("the kept key changed")
	}
}
