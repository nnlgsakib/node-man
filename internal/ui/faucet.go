package ui

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The faucet: the chain kind's faucet.yaml, applied like the explorer (applyApp). Its key is
// Secret faucet (PRIVATE_KEY), made once and kept when the faucet is removed: it may hold coins.

type faucetValues struct {
	Host, Server, Provider, Symbol, Name, CaptchaSite, CertResolver, Namespace string
	Explorer, RPC                                                              string // public URLs for the page: tx links, "add to wallet"
	KeySum                                                                     string // a hash of its key: the pods roll when the key changes
	Amount                                                                     float64
	Minutes, ProxyCount                                                        int
	Plain                                                                      bool // plain HTTP (public access: test)
	Private                                                                    bool // not published: no public router
}

const faucetName = "faucet"

func (s *Server) faucet(w http.ResponseWriter, r *http.Request) {
	ctx, ns := r.Context(), r.PathValue("ns")
	var ing networkingv1.Ingress
	err := s.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: faucetName}, &ing)
	if apierrors.IsNotFound(err) {
		c, err := s.chainIn(r, ns)
		if err != nil {
			reply(w, nil, err)
			return
		}
		k, err := loadKind(kindOf(c))
		reply(w, map[string]any{"deployed": false, "available": err == nil && k.Faucet != "", "adminWallet": s.adminKey(ctx, ns) != ""}, nil)
		return
	}
	if err != nil {
		reply(w, nil, err)
		return
	}
	var v faucetValues
	json.Unmarshal([]byte(ing.Annotations["node-man.io/"+faucetName]), &v)
	out := map[string]any{"deployed": true, "values": v, "url": s.edge(ctx).url(v.Host, false), "adminWallet": s.adminKey(ctx, ns) != ""}
	var d appsv1.Deployment
	if s.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: faucetName}, &d) == nil {
		out["ready"] = d.Status.ReadyReplicas > 0
	}
	hc := &http.Client{Timeout: 3 * time.Second}
	var info struct{ Account string }
	if res, err := hc.Get(fmt.Sprintf("http://faucet.%s.svc:8080/api/info", ns)); err == nil {
		json.NewDecoder(res.Body).Decode(&info)
		res.Body.Close()
	}
	if info.Account != "" {
		out["account"] = info.Account
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "eth_getBalance", "params": []string{info.Account, "latest"}})
		var bal struct{ Result string }
		if res, err := hc.Post(v.Provider, "application/json", bytes.NewReader(body)); err == nil {
			json.NewDecoder(res.Body).Decode(&bal)
			res.Body.Close()
		}
		if b, ok := new(big.Int).SetString(bal.Result, 0); ok {
			out["balance"], _ = new(big.Float).Quo(new(big.Float).SetInt(b), big.NewFloat(1e18)).Float64()
		}
	}
	reply(w, out, nil)
}

// deployFaucet: deploy or update. Amount, Minutes, Symbol default to 1, 1440, the chain kind's
// symbol; the provider is the network's EVM endpoint (its Service, inside the cluster).
func (s *Server) deployFaucet(w http.ResponseWriter, r *http.Request) {
	var in struct {
		faucetValues
		CaptchaSecret string
		Wallet        string // what it pays from: "new" (its own key, kept; the default), "key" (Key, pasted), "admin" (the network's admin wallet, when kept here)
		Key           string
	}
	if !readJSON(w, r, &in) {
		return
	}
	ctx, ns := r.Context(), r.PathValue("ns")
	c, err := s.chainIn(r, ns)
	if err != nil {
		reply(w, nil, err)
		return
	}
	k, err := loadKind(kindOf(c))
	if err != nil || k.Faucet == "" {
		bad(w, "this chain kind has no faucet")
		return
	}
	v := in.faucetValues
	v.Namespace, v.Name = ns, ns
	for _, e := range c.Spec.Endpoints {
		for _, p := range c.Spec.Ports {
			if e.Port == "evm" && p.Name == "evm" {
				v.Provider = fmt.Sprintf("http://%s-%s.%s.svc:%d", c.Name, e.Name, ns, p.Port)
			}
		}
	}
	switch {
	case v.Host == "":
		bad(w, "an address (host) is needed")
		return
	case v.Provider == "":
		bad(w, "give the network an EVM endpoint first (Chain tab, Domain)")
		return
	case v.Amount < 0 || v.Minutes < 0:
		bad(w, "amount and wait must be positive")
		return
	}
	if v.Amount == 0 {
		v.Amount = 1
	}
	if v.Minutes == 0 {
		v.Minutes = 1440
	}
	if v.Symbol == "" {
		v.Symbol = k.Net.Symbol
	}
	var port string
	s.edgeValues(ctx, c.Annotations[leAnnot] == "true", &port, &v.CertResolver, &v.Plain)
	v.ProxyCount = s.proxyCount(ctx)
	// the page's links: the explorer, and the public EVM endpoint for "add to wallet"
	if info, _, _, err := s.chainInfo(r); err == nil {
		v.Explorer, _ = info["explorer"].(string)
		for _, e := range c.Spec.Endpoints {
			if e.Port == "evm" && published(c, e.Name) {
				v.RPC = s.endpointURL(ctx, e)
			}
		}
	}
	// what it pays from
	key := ""
	switch in.Wallet {
	case "admin":
		if key = s.adminKey(ctx, ns); key == "" {
			bad(w, "no admin wallet kept here: this network's admin wallet is someone's own")
			return
		}
	case "key":
		key = strings.TrimPrefix(strings.TrimSpace(in.Key), "0x")
		if !regexp.MustCompile(`^[0-9a-fA-F]{64}$`).MatchString(key) {
			bad(w, "a private key: 64 hex digits")
			return
		}
	case "", "new":
	default:
		bad(w, "wallet: new, key or admin")
		return
	}
	// its key: made once (kept when the faucet goes: it may hold coins), or the one chosen; the
	// captcha secret when given
	sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: faucetName, Namespace: ns}}
	err = s.c.Get(ctx, client.ObjectKeyFromObject(sec), sec)
	switch {
	case apierrors.IsNotFound(err):
		if key == "" {
			key = randHex(32)
		}
		sec.Data = map[string][]byte{"PRIVATE_KEY": []byte(key)}
		if in.CaptchaSecret != "" {
			sec.Data["HCAPTCHA_SECRET"] = []byte(in.CaptchaSecret)
		}
		err = s.c.Create(ctx, sec)
	case err == nil && (key != "" || in.CaptchaSecret != ""):
		if key != "" {
			sec.Data["PRIVATE_KEY"] = []byte(key)
		}
		if in.CaptchaSecret != "" {
			sec.Data["HCAPTCHA_SECRET"] = []byte(in.CaptchaSecret)
		}
		err = s.c.Update(ctx, sec)
	}
	if err != nil {
		reply(w, nil, err)
		return
	}
	sum := sha256.Sum256(sec.Data["PRIVATE_KEY"])
	v.KeySum = hex.EncodeToString(sum[:6])
	if err := s.rateLimit(ctx, ns); err != nil {
		reply(w, nil, err)
		return
	}
	if err := s.applyApp(ctx, ns, faucetName, k.Faucet, v); err != nil {
		reply(w, nil, err)
		return
	}
	reply(w, v, nil)
}

// deleteFaucet: its workload, service and address. The key stays (Secret faucet).
func (s *Server) deleteFaucet(w http.ResponseWriter, r *http.Request) {
	ctx, ns := r.Context(), r.PathValue("ns")
	for _, o := range []client.Object{
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: faucetName, Namespace: ns}},
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: faucetName, Namespace: ns}},
		&networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: faucetName, Namespace: ns}},
	} {
		if err := s.c.Delete(ctx, o); client.IgnoreNotFound(err) != nil {
			reply(w, nil, err)
			return
		}
	}
	reply(w, "ok", nil)
}
