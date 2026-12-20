// Package transfer copies a node's volume to another server, over HTTP between two pods: Serve
// next to the node's data (read only), Pull on the new server. Pull may run again and again: only
// files that changed since are sent, so most of the copy happens while the node still runs, and
// the final pass, with the node stopped, is short. The final pass checks the copy file by file.
package transfer

import (
	"archive/tar"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Port of Serve; TokenEnv: the secret both pods get.
const (
	Port     = 9901
	TokenEnv = "NODE_MAN_TRANSFER_TOKEN"
	listName = ".node-man-list" // the stream's first entry: the source's files
)

// entry: what makes two files the same without reading them.
type entry struct {
	Size  int64       `json:"s"`
	MTime int64       `json:"t"` // ns; 0 for directories
	Mode  fs.FileMode `json:"m"`
	UID   int         `json:"u"`
	GID   int         `json:"g"`
	Link  string      `json:"l,omitempty"`
}

// racy: a file changed this shortly before it is read may change again with the same time stamp.
const racy = 2 * time.Second

// list: the files, directories and links under root (other kinds, sockets say, are left out).
func list(root *os.Root) (map[string]entry, error) {
	out := map[string]entry{}
	err := fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		var fi fs.FileInfo
		if err == nil {
			fi, err = root.Lstat(p)
		}
		if os.IsNotExist(err) && p != "." { // the node removed it meanwhile
			return nil
		}
		if err != nil {
			return err
		}
		e := entry{Mode: fi.Mode()}
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			e.UID, e.GID = int(st.Uid), int(st.Gid)
		}
		switch {
		case fi.IsDir():
		case fi.Mode().IsRegular():
			e.Size, e.MTime = fi.Size(), fi.ModTime().UnixNano()
		case fi.Mode()&fs.ModeSymlink != 0:
			if e.Link, err = root.Readlink(p); err != nil {
				return err
			}
		default:
			return nil
		}
		out[p] = e
		return nil
	})
	return out, err
}

// Handler serves dir. POST / with the files the other side has answers a tar: the list of the
// source's files, then those that differ. ?final=1: the node is stopped, nothing may change.
func Handler(dir, token string) http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /", func(http.ResponseWriter, *http.Request) {}) // readiness
	m.HandleFunc("POST /", func(w http.ResponseWriter, r *http.Request) {
		got, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if token == "" || subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var have map[string]entry
		if err := json.NewDecoder(r.Body).Decode(&have); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer root.Close()
		files, err := list(root)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if err := send(w, root, files, have, r.URL.Query().Get("final") == "1"); err != nil {
			log.Printf("transfer: %v", err)
			panic(http.ErrAbortHandler) // the other side sees a broken stream, not a short one
		}
	})
	return m
}

func Serve(dir string) error {
	return http.ListenAndServe(fmt.Sprintf(":%d", Port), Handler(dir, os.Getenv(TokenEnv)))
}

// changed: the paths of files that have does not hold as they are, parents before children.
func changed(files, have map[string]entry) []string {
	var out []string
	for p, e := range files {
		if h, ok := have[p]; !ok || h != e {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

func send(w io.Writer, root *os.Root, files, have map[string]entry, final bool) error {
	tw := tar.NewWriter(w)
	b, _ := json.Marshal(files)
	if err := tw.WriteHeader(&tar.Header{Name: listName, Typeflag: tar.TypeReg, Size: int64(len(b))}); err != nil {
		return err
	}
	if _, err := tw.Write(b); err != nil {
		return err
	}
	for _, p := range changed(files, have) {
		e := files[p]
		h := &tar.Header{Name: p, Typeflag: tar.TypeReg, Size: e.Size}
		if e.Mode.IsDir() {
			h.Typeflag = tar.TypeDir
		} else if e.Link != "" {
			h.Typeflag, h.Linkname = tar.TypeSymlink, e.Link
		}
		if h.Typeflag != tar.TypeReg {
			if err := tw.WriteHeader(h); err != nil {
				return err
			}
			continue
		}
		f, err := root.Open(p)
		if os.IsNotExist(err) && !final {
			continue
		}
		if err != nil {
			return err
		}
		if !final && time.Since(time.Unix(0, e.MTime)) < racy {
			h.PAXRecords = map[string]string{"NODEMAN.again": "1"}
		}
		if err = tw.WriteHeader(h); err == nil {
			var n int64
			n, err = io.Copy(tw, io.LimitReader(f, e.Size))
			if err == nil && n < e.Size {
				if final {
					err = fmt.Errorf("%s got shorter: is the node really stopped?", p)
				} else { // cut off while read: its new time stamp gets it sent again
					_, err = io.CopyN(tw, zeros{}, e.Size-n)
				}
			}
		}
		f.Close()
		if err != nil {
			return err
		}
	}
	return tw.Close()
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// Progress of one pass, printed as a JSON line.
type Progress struct {
	Pass        int
	Final       bool
	Done, Total int64
}

// Pull copies from url into dir. Not final: passes while the node runs, until one was short (or
// five). final: one pass, then the copy must match the source's list.
func Pull(url, dir string, final bool) error {
	for pass := 1; ; pass++ {
		t := time.Now()
		if err := pull(url, os.Getenv(TokenEnv), dir, pass, final); err != nil {
			return err
		}
		if final || pass == 5 || time.Since(t) < 20*time.Second {
			syscall.Sync()
			return nil
		}
	}
}

func pull(url, token, dir string, pass int, final bool) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	have, err := list(root)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(have)
	if final {
		url += "?final=1"
	}
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	tr := tar.NewReader(resp.Body)
	h, err := tr.Next()
	if err != nil {
		return fmt.Errorf("the file list: %w", err)
	}
	var files map[string]entry
	if h.Name != listName {
		return fmt.Errorf("the file list is missing")
	}
	if err := json.NewDecoder(tr).Decode(&files); err != nil {
		return fmt.Errorf("the file list: %w", err)
	}
	// what the node removed goes first (children before parents), also to make room
	gone := []string{}
	for p := range have {
		if f, ok := files[p]; !ok || f.Mode.Type() != have[p].Mode.Type() {
			gone = append(gone, p)
		}
	}
	slices.Sort(gone)
	for _, p := range slices.Backward(gone) {
		if err := root.RemoveAll(p); err != nil {
			return err
		}
	}
	pr := Progress{Pass: pass, Final: final}
	grow := int64(0)
	for _, p := range changed(files, have) {
		pr.Total += files[p].Size
		grow += files[p].Size - have[p].Size
	}
	var st syscall.Statfs_t
	if syscall.Statfs(dir, &st) == nil {
		if free := int64(st.Bavail) * int64(st.Bsize); grow > free {
			return fmt.Errorf("not enough room on this server: %d MB more needed, %d MB free", grow>>20, free>>20)
		}
	}
	say := func() { b, _ := json.Marshal(pr); fmt.Println(string(b)) }
	say()
	last := time.Now()
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		e, ok := files[h.Name]
		if !ok {
			return fmt.Errorf("unexpected file %q", h.Name)
		}
		if err := write(root, h, e, countReader{tr, func(n int) {
			pr.Done += int64(n)
			if time.Since(last) > 2*time.Second {
				last = time.Now()
				say()
			}
		}}); err != nil {
			return fmt.Errorf("%s: %w", h.Name, err)
		}
	}
	say()
	if !final {
		return nil
	}
	now, err := list(root)
	if err != nil {
		return err
	}
	if bad := changed(files, now); len(bad) > 0 || len(now) != len(files) {
		return fmt.Errorf("the copy differs from the source (%d files, %d there; first difference %q)", len(now), len(files), strings.Join(bad[:min(1, len(bad))], ""))
	}
	return nil
}

type countReader struct {
	r   io.Reader
	add func(int)
}

func (c countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.add(n)
	return n, err
}

// write: one entry, then its owner and mode; a file's time stamp last, so a file cut off halfway
// is never taken for a good one.
func write(root *os.Root, h *tar.Header, e entry, body io.Reader) error {
	p := h.Name
	if err := root.MkdirAll(path.Dir(p), 0o700); err != nil {
		return err
	}
	switch h.Typeflag {
	case tar.TypeDir:
		if err := root.MkdirAll(p, 0o700); err != nil {
			return err
		}
	case tar.TypeSymlink:
		if err := root.RemoveAll(p); err != nil {
			return err
		}
		if err := root.Symlink(h.Linkname, p); err != nil {
			return err
		}
		return root.Lchown(p, e.UID, e.GID)
	default:
		f, err := root.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		if _, err := io.Copy(f, body); err != nil {
			f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
	}
	if err := root.Lchown(p, e.UID, e.GID); err != nil {
		return err
	}
	if err := root.Chmod(p, e.Mode); err != nil {
		return err
	}
	if h.Typeflag == tar.TypeDir {
		return nil
	}
	t := time.Unix(0, e.MTime)
	if h.PAXRecords["NODEMAN.again"] != "" {
		t = time.Unix(0, 0)
	}
	return root.Chtimes(p, t, t)
}
