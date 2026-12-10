package ui

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"rsc.io/qr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// One admin: a password and an authenticator app (TOTP, RFC 6238), kept in Secret node-man-ui
// with the session key. No password yet: setup, with a one-time token printed in the log.
// Forgot both: delete the Secret's password and totp keys, restart the pod, set up again.
const secretName = "node-man-ui"

type auth struct {
	mu       sync.Mutex
	c        client.Client
	ns       string
	sec      corev1.Secret
	setupTok string
	pending  string // TOTP secret shown during setup, until its first code is confirmed
	pendingH []byte // its password hash
	lastStep int64  // a code is good once
	fails    map[string][]time.Time
	open     bool // test mode (NODE_MAN_UI_NO_LOGIN=1): no login, no re-checks
}

func (a *auth) load(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	err := a.c.Get(ctx, client.ObjectKey{Namespace: a.ns, Name: secretName}, &a.sec)
	if apierrors.IsNotFound(err) {
		a.sec = corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: a.ns, Name: secretName}}
		err = a.c.Create(ctx, &a.sec)
	}
	if err != nil {
		return err
	}
	if a.sec.Data == nil {
		a.sec.Data = map[string][]byte{}
	}
	if len(a.sec.Data["password"]) == 0 {
		a.setupTok = randHex(12)
		log.Printf("dashboard setup token (first login): %s", a.setupTok)
	}
	return nil
}

// save writes the Secret's keys (the caller holds mu).
func (a *auth) save(ctx context.Context, kv map[string][]byte) error {
	s := a.sec.DeepCopy()
	for k, v := range kv {
		s.Data[k] = v
	}
	if err := a.c.Update(ctx, s); err != nil {
		return err
	}
	a.sec = *s
	return nil
}

func (a *auth) get(k string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return string(a.sec.Data[k])
}

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func totpAt(secret string, step int64) string {
	k, _ := b32.DecodeString(secret)
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	m := hmac.New(sha1.New, k)
	m.Write(msg[:])
	h := m.Sum(nil)
	o := h[19] & 15
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(h[o:])&0x7fffffff)%1000000)
}

// totpStep: the time step the code belongs to (now, or one step either side), 0 if none.
func totpStep(secret, code string) int64 {
	now := time.Now().Unix() / 30
	for _, s := range []int64{now, now - 1, now + 1} {
		if hmac.Equal([]byte(totpAt(secret, s)), []byte(code)) {
			return s
		}
	}
	return 0
}

// clientIP: behind Traefik (externalTrafficPolicy Local) the last X-Forwarded-For is the client.
func clientIP(r *http.Request) string {
	if f := r.Header.Get("X-Forwarded-For"); f != "" {
		p := strings.Split(f, ",")
		return strings.TrimSpace(p[len(p)-1])
	}
	h, _, _ := net.SplitHostPort(r.RemoteAddr)
	return h
}

// limited: 5 failed attempts from one address in 10 minutes lock it out until they age.
func (a *auth) limited(ip string) bool {
	var keep []time.Time
	for _, t := range a.fails[ip] {
		if time.Since(t) < 10*time.Minute {
			keep = append(keep, t)
		}
	}
	a.fails[ip] = keep
	return len(keep) >= 5
}

// fail: one more wrong try. Tries while locked out do not count, else each one would restart
// the 10 minutes and a right code could never get through.
func (a *auth) fail(ip string) {
	if !a.limited(ip) {
		a.fails[ip] = append(a.fails[ip], time.Now())
	}
	time.Sleep(time.Second)
}

// deny: the answer to a wrong password or code; while locked out, how long is left (every try
// fails until then, right or wrong).
func (a *auth) deny(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	locked := a.limited(clientIP(r))
	f := a.fails[clientIP(r)] // pruned by limited: the oldest wrong try in the 10 minutes first
	a.mu.Unlock()
	if locked {
		left := time.Until(f[0].Add(10 * time.Minute)).Round(time.Minute)
		http.Error(w, fmt.Sprintf("5 wrong tries: locked for %v more (every try fails until then, right or wrong)", max(left, time.Minute)), http.StatusTooManyRequests)
		return
	}
	http.Error(w, "wrong password or code (5 wrong tries lock it for 10 minutes)", http.StatusForbidden)
}

const cookieName = "node_man"

func (a *auth) cookie(w http.ResponseWriter) {
	exp := strconv.FormatInt(time.Now().Add(12*time.Hour).Unix(), 10)
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: exp + "." + a.sign(exp), Path: "/",
		HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, MaxAge: 12 * 3600})
}

func (a *auth) sign(s string) string {
	m := hmac.New(sha256.New, []byte(a.get("session")))
	m.Write([]byte(s))
	return hex.EncodeToString(m.Sum(nil))
}

func (a *auth) valid(r *http.Request) bool {
	if a.open {
		return true
	}
	c, err := r.Cookie(cookieName)
	if err != nil || a.get("session") == "" {
		return false
	}
	exp, sig, ok := strings.Cut(c.Value, ".")
	t, err := strconv.ParseInt(exp, 10, 64)
	return ok && err == nil && time.Now().Unix() < t && hmac.Equal([]byte(sig), []byte(a.sign(exp)))
}

// state: what the login page shows.
func (a *auth) state(w http.ResponseWriter, r *http.Request) {
	reply(w, map[string]bool{"setup": a.get("password") == "" && !a.open, "loggedIn": a.valid(r), "noLogin": a.open}, nil)
}

// setup step 1: the setup token and a password; answers the authenticator secret and its QR code.
func (a *auth) setup(w http.ResponseWriter, r *http.Request) {
	var in struct{ Token, Password string }
	if !readJSON(w, r, &in) {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	ip := clientIP(r)
	if len(a.sec.Data["password"]) > 0 || a.limited(ip) || !hmac.Equal([]byte(in.Token), []byte(a.setupTok)) {
		a.fail(ip)
		http.Error(w, "wrong setup token (see: kubectl -n node-man logs deploy/node-man-ui)", http.StatusForbidden)
		return
	}
	if len(in.Password) < 12 {
		http.Error(w, "password: at least 12 characters", http.StatusBadRequest)
		return
	}
	k := make([]byte, 20)
	rand.Read(k)
	a.pending = b32.EncodeToString(k)
	uri := "otpauth://totp/node-man:admin?issuer=node-man&secret=" + a.pending
	code, err := qr.Encode(uri, qr.M)
	if err != nil {
		reply(w, nil, err)
		return
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
	a.pendingH = hash
	reply(w, map[string]string{"secret": a.pending, "qr": "data:image/png;base64," + base64.StdEncoding.EncodeToString(code.PNG())}, nil)
}

// setup step 2: the first code from the app; then the account exists and this browser is in.
func (a *auth) confirm(w http.ResponseWriter, r *http.Request) {
	var in struct{ Token, Code string }
	if !readJSON(w, r, &in) {
		return
	}
	a.mu.Lock()
	ip := clientIP(r)
	if a.pending == "" || a.limited(ip) || !hmac.Equal([]byte(in.Token), []byte(a.setupTok)) || totpStep(a.pending, in.Code) == 0 {
		a.fail(ip)
		a.mu.Unlock()
		http.Error(w, "wrong code", http.StatusForbidden)
		return
	}
	err := a.save(r.Context(), map[string][]byte{"password": a.pendingH, "totp": []byte(a.pending), "session": []byte(randHex(32))})
	if err == nil {
		a.pending, a.setupTok = "", ""
	}
	a.mu.Unlock()
	if err == nil {
		a.cookie(w)
	}
	reply(w, "ok", err)
}

func (a *auth) login(w http.ResponseWriter, r *http.Request) {
	var in struct{ Password, Code string }
	if !readJSON(w, r, &in) {
		return
	}
	a.mu.Lock()
	ip := clientIP(r)
	ok := !a.limited(ip) && bcrypt.CompareHashAndPassword(a.sec.Data["password"], []byte(in.Password)) == nil
	step := int64(0)
	if ok {
		step = totpStep(string(a.sec.Data["totp"]), in.Code)
		ok = step > a.lastStep
	}
	if !ok {
		a.fail(ip)
		a.mu.Unlock()
		a.deny(w, r)
		return
	}
	a.lastStep = step
	a.mu.Unlock()
	a.cookie(w)
	reply(w, "ok", nil)
}

func (a *auth) logout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Path: "/", MaxAge: -1, HttpOnly: true, Secure: true})
	reply(w, "ok", nil)
}

// password change: the current password and a code; a new session key logs out every browser.
func (a *auth) password(w http.ResponseWriter, r *http.Request) {
	var in struct{ Old, New, Code string }
	if !readJSON(w, r, &in) {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	ip := clientIP(r)
	if a.limited(ip) || bcrypt.CompareHashAndPassword(a.sec.Data["password"], []byte(in.Old)) != nil || totpStep(string(a.sec.Data["totp"]), in.Code) == 0 {
		a.fail(ip)
		http.Error(w, "wrong password or code", http.StatusForbidden)
		return
	}
	if len(in.New) < 12 {
		http.Error(w, "password: at least 12 characters", http.StatusBadRequest)
		return
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte(in.New), bcrypt.DefaultCost)
	reply(w, "ok", a.save(r.Context(), map[string][]byte{"password": hash, "session": []byte(randHex(32))}))
}

// recheck: the password and a current code again, for the most sensitive actions (key export).
// Failures count towards the same lockout as logins.
func (a *auth) recheck(r *http.Request, password, code string) bool {
	if a.open {
		return true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	ip := clientIP(r)
	if a.limited(ip) || bcrypt.CompareHashAndPassword(a.sec.Data["password"], []byte(password)) != nil || totpStep(string(a.sec.Data["totp"]), code) == 0 {
		a.fail(ip)
		return false
	}
	return true
}
