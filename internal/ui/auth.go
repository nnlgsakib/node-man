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
	pending  string         // TOTP secret shown during setup, until its first code is confirmed
	pendingH []byte         // its password hash
	used     map[int64]bool // time steps whose code was used: a code is good once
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

const cookieName = "node_man"

// cookie: a session for 30 days on this browser; it also records when the password and a code
// were last given (now), for freshFor.
func (a *auth) cookie(w http.ResponseWriter) {
	now := time.Now()
	v := strconv.FormatInt(now.Add(sessionFor).Unix(), 10) + "." + strconv.FormatInt(now.Unix(), 10)
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: v + "." + a.sign(v), Path: "/",
		HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, MaxAge: int(sessionFor.Seconds())})
}

const sessionFor = 30 * 24 * time.Hour

func (a *auth) sign(s string) string {
	m := hmac.New(sha256.New, []byte(a.get("session")))
	m.Write([]byte(s))
	return hex.EncodeToString(m.Sum(nil))
}

// session: whether r has a valid session, and when its password and code were given.
func (a *auth) session(r *http.Request) (bool, time.Time) {
	c, err := r.Cookie(cookieName)
	if err != nil || a.get("session") == "" {
		return false, time.Time{}
	}
	i := strings.LastIndex(c.Value, ".")
	if i < 0 {
		return false, time.Time{}
	}
	v, sig := c.Value[:i], c.Value[i+1:]
	exp, at, _ := strings.Cut(v, ".")
	e, err1 := strconv.ParseInt(exp, 10, 64)
	t, err2 := strconv.ParseInt(at, 10, 64)
	if err1 != nil || err2 != nil || time.Now().Unix() >= e || !hmac.Equal([]byte(sig), []byte(a.sign(v))) {
		return false, time.Time{}
	}
	return true, time.Unix(t, 0)
}

func (a *auth) valid(r *http.Request) bool {
	ok, _ := a.session(r)
	return a.open || ok
}

// fresh: how long sensitive actions still need no password and code (freshFor after the last).
func (a *auth) fresh(r *http.Request) time.Duration {
	if a.open {
		return freshFor
	}
	ok, at := a.session(r)
	if !ok {
		return 0
	}
	return max(freshFor-time.Since(at), 0)
}

// state: what the login page shows; fresh: seconds left without re-checks.
func (a *auth) state(w http.ResponseWriter, r *http.Request) {
	reply(w, map[string]any{"setup": a.get("password") == "" && !a.open, "loggedIn": a.valid(r), "noLogin": a.open,
		"fresh": int(a.fresh(r).Seconds())}, nil)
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
		a.used[totpStep(string(a.sec.Data["totp"]), in.Code)] = true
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
	why := a.verify(clientIP(r), in.Password, in.Code)
	a.mu.Unlock()
	if why != "" {
		refuse(w, why)
		return
	}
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
	if len(in.New) < 12 {
		http.Error(w, "password: at least 12 characters", http.StatusBadRequest)
		return
	}
	a.mu.Lock()
	why := a.verify(clientIP(r), in.Old, in.Code)
	var err error
	if why == "" {
		hash, _ := bcrypt.GenerateFromPassword([]byte(in.New), bcrypt.DefaultCost)
		err = a.save(r.Context(), map[string][]byte{"password": hash, "session": []byte(randHex(32))})
	}
	a.mu.Unlock()
	if why != "" {
		refuse(w, why)
		return
	}
	if err == nil {
		a.cookie(w) // a new session key logged out every browser: this one stays in
	}
	reply(w, "ok", err)
}

// recheck: for the most sensitive actions (key export): nothing within freshFor of the last
// password and code, else them again (a wrong one counts towards the lock). On false the answer
// is written.
func (a *auth) recheck(w http.ResponseWriter, r *http.Request, password, code string) bool {
	if password == "" && code == "" {
		if a.fresh(r) > 0 {
			return true
		}
		http.Error(w, "enter your password and a code again (it has been more than 10 minutes)", http.StatusForbidden)
		return false
	}
	a.mu.Lock()
	why := a.verify(clientIP(r), password, code)
	a.mu.Unlock()
	if why != "" {
		refuse(w, why)
		return false
	}
	a.cookie(w)
	return true
}

// clientIP: who is asking. X-Forwarded-For from the right, past the cluster's own hops (Traefik,
// cloudflared: pod addresses): the first other address. Traefik drops the header from anyone it
// does not trust, and the dashboard's own HTTPS port drops it too, so it cannot be faked.
func clientIP(r *http.Request) string {
	if f := r.Header.Get("X-Forwarded-For"); f != "" {
		p := strings.Split(f, ",")
		for i := len(p) - 1; i >= 0; i-- {
			ip := net.ParseIP(strings.TrimSpace(p[i]))
			if ip != nil && (i == 0 || !podNet.Contains(ip)) {
				return ip.String()
			}
		}
	}
	h, _, _ := net.SplitHostPort(r.RemoteAddr)
	return h
}

var _, podNet, _ = net.ParseCIDR(podCIDR)

const (
	maxTries = 5
	lockFor  = 10 * time.Minute
	freshFor = 10 * time.Minute // after a login or a re-check, sensitive actions ask nothing more
)

// limited: maxTries wrong tries from one address in lockFor lock it out until they age.
func (a *auth) limited(ip string) bool {
	var keep []time.Time
	for _, t := range a.fails[ip] {
		if time.Since(t) < lockFor {
			keep = append(keep, t)
		}
	}
	a.fails[ip] = keep
	return len(keep) >= maxTries
}

// fail: one more wrong try. Tries while locked out do not count, else each one would restart
// the lock and a right code could never get through.
func (a *auth) fail(ip string) {
	if !a.limited(ip) {
		a.fails[ip] = append(a.fails[ip], time.Now())
	}
	time.Sleep(time.Second)
}

// verify: the password and a code, from ip; "" when right, else why not in words. A wrong one
// counts towards the lock. The caller holds mu.
func (a *auth) verify(ip, password, code string) string {
	if a.limited(ip) {
		left := max(int(time.Until(a.fails[ip][0].Add(lockFor)).Round(time.Minute).Minutes()), 1)
		return fmt.Sprintf("%d wrong tries: locked for %d more minutes (until then every try fails, right or wrong)", maxTries, left)
	}
	if bcrypt.CompareHashAndPassword(a.sec.Data["password"], []byte(password)) != nil {
		a.fail(ip)
		return "wrong password" + a.triesLeft(ip)
	}
	step, why := a.checkCode(strings.TrimSpace(code))
	if why == "wrong code" {
		a.fail(ip)
		return why + a.triesLeft(ip)
	}
	if why != "" { // a used code, clocks apart: right password, the app's code: not counted
		return why
	}
	a.used[step] = true // a code is good once
	for s := range a.used {
		if s < step-4 {
			delete(a.used, s)
		}
	}
	return ""
}

func (a *auth) triesLeft(ip string) string {
	if n := maxTries - len(a.fails[ip]); n > 0 {
		return fmt.Sprintf(" (%d more wrong tries lock it for %d minutes)", n, int(lockFor.Minutes()))
	}
	return fmt.Sprintf(" (locked for %d minutes now)", int(lockFor.Minutes()))
}

// checkCode: the time step of a current code (now, or one step either side), not used before;
// else why not. A code of a step further off means the phone's clock and the server's disagree:
// said so, and refused.
func (a *auth) checkCode(code string) (int64, string) {
	secret := string(a.sec.Data["totp"])
	if s := totpStep(secret, code); s != 0 {
		if a.used[s] {
			return 0, "this code was used already: wait for the next one"
		}
		return s, ""
	}
	now := time.Now().Unix() / 30
	for d := int64(2); d <= 20; d++ {
		for _, s := range []int64{now - d, now + d} {
			if hmac.Equal([]byte(totpAt(secret, s)), []byte(code)) {
				return 0, fmt.Sprintf("your phone and this server disagree on the time by about %d seconds (server: %s UTC). Set the phone's date and time to automatic; if it is, fix the server's clock (timedatectl set-ntp true)",
					d*30, time.Now().UTC().Format("15:04:05"))
			}
		}
	}
	return 0, "wrong code"
}

// refuse: why the password or code did not do, with 429 while locked out.
func refuse(w http.ResponseWriter, why string) {
	st := http.StatusForbidden
	if strings.HasPrefix(why, strconv.Itoa(maxTries)+" wrong tries: locked") {
		st = http.StatusTooManyRequests
	}
	http.Error(w, why, st)
}
