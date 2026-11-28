package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/net/webdav"
)

var allowedMethods = map[string]bool{
	"OPTIONS":   true,
	"PROPFIND":  true,
	"MKCOL":     true,
	"GET":       true,
	"HEAD":      true,
	"DELETE":    true,
	"PUT":       true,
	"PROPPATCH": true,
	"COPY":      true,
	"MOVE":      true,
	"LOCK":      true,
	"UNLOCK":    true,
}

// fakeLockSystem implements a no-op WebDAV lock system.
// This is required to support Windows WebDAV clients (like Notepad and WPS).
// Windows editors use a sequence of: PUT -> LOCK -> DELETE (with lock token) -> PUT.
// A real lock system blocks the DELETE step, causing the file to remain locked
// and subsequent saves to fail.
type fakeLockSystem struct{}

func (fakeLockSystem) Confirm(now time.Time, name0, name1 string, conditions ...webdav.Condition) (func(), error) {
	return func() {}, nil
}

func (fakeLockSystem) Create(now time.Time, details webdav.LockDetails) (string, error) {
	return "opaquelocktoken:fake-windows-lock-token", nil
}

func (fakeLockSystem) Refresh(now time.Time, token string, duration time.Duration) (webdav.LockDetails, error) {
	return webdav.LockDetails{
		Root:      "/",
		Duration:  duration,
		ZeroDepth: true,
	}, nil
}

func (fakeLockSystem) Unlock(now time.Time, token string) error {
	return nil
}

func main() {
	root := os.Getenv("ROOT")
	addr := ":" + os.Getenv("PORT")
	prefix := os.Getenv("WEBDAV_PREFIX")
	maxBodyMB, err := strconv.ParseInt(os.Getenv("MAX_BODY_MB"), 10, 64)
	if err != nil {
		log.Fatalf("invalid MAX_BODY_MB: %v", err)
	}
	maxBodyBytes := maxBodyMB * 1024 * 1024
	token := os.Getenv("WEBDAV_TOKEN")
	if token == "" {
		log.Fatal("WEBDAV_TOKEN is required")
	}

	handler := &webdav.Handler{
		Prefix:     strings.TrimRight(prefix, "/"),
		FileSystem: webdav.Dir(root),
		LockSystem: fakeLockSystem{},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if !allowedMethods[r.Method] {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		if !authorized(r, token) {
			w.Header().Set("WWW-Authenticate", `Basic realm="HighClaws WebDAV"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		cleanRequestPath, err := cleanNamespacePath(r.URL.EscapedPath())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		r.URL.Path = cleanRequestPath
		r.URL.RawPath = ""

		if destination := r.Header.Get("Destination"); destination != "" {
			cleanDest, err := cleanDestination(r, destination)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			r.Header.Set("Destination", cleanDest)
		}

		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		if r.Method == "PROPPATCH" {
			handlePropPatch(w, r)
			return
		}
		// The library's PUT truncates the file and writes in place, so a failed
		// save (e.g. a full disk) leaves it empty or cut off.
		if r.Method == "PUT" {
			atomicPut(w, r, handler)
			return
		}

		handler.ServeHTTP(w, r)
	})

	server := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
	}

	log.Printf("WebDAV serving %s on %s", root, addr)
	log.Fatal(server.ListenAndServe())
}

func authorized(r *http.Request, token string) bool {
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return subtle.ConstantTimeCompare([]byte(strings.TrimPrefix(auth, "Bearer ")), []byte(token)) == 1
	}
	_, password, ok := r.BasicAuth()
	return ok && subtle.ConstantTimeCompare([]byte(password), []byte(token)) == 1
}

func atomicPut(w http.ResponseWriter, r *http.Request, h *webdav.Handler) {
	ctx, fs := r.Context(), h.FileSystem
	name := strings.TrimPrefix(r.URL.Path, h.Prefix)
	// Keep the existing file's mode (e.g. 0755 run.sh stays executable);
	// new files get 0666 minus umask, usually 0644.
	perm := os.FileMode(0666)
	if fi, err := fs.Stat(ctx, name); err == nil {
		perm = fi.Mode().Perm()
	}
	// Same folder so the rename stays on one filesystem; a fixed-length name
	// so a 250-byte dst file name still fits: report.txt -> .put-XXXX.
	tmp := path.Join(path.Dir(name), ".put-"+rand.Text())
	f, err := fs.OpenFile(ctx, tmp, os.O_WRONLY|os.O_CREATE, perm)
	if err == nil {
		// Write the uploaded content to temp file .put-XXXX; dst file is untouched.
		_, err = io.Copy(f, r.Body)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
	}
	if err == nil {
		// Atomically mv the fully written temp file .put-XXXX onto dst file.
		err = fs.Rename(ctx, tmp, name)
	}
	if err == nil {
		w.WriteHeader(http.StatusCreated)
	} else {
		// rm -f the partial temp file .put-XXXX; dst file is untouched.
		fs.RemoveAll(ctx, tmp)
		status := http.StatusInternalServerError
		if errors.Is(err, syscall.ENOSPC) {
			status = http.StatusInsufficientStorage
		}
		http.Error(w, http.StatusText(status), status)
	}
}

func handlePropPatch(w http.ResponseWriter, r *http.Request) {
	props, err := propPatchNames(r)
	if err != nil {
		http.Error(w, "invalid PROPPATCH body", http.StatusBadRequest)
		return
	}

	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(http.StatusMultiStatus)
	_, _ = w.Write([]byte(propPatchResponse(r.URL.EscapedPath(), props)))
}

func propPatchNames(r *http.Request) ([]xml.Name, error) {
	decoder := xml.NewDecoder(r.Body)
	props := make([]xml.Name, 0)
	inProp := false
	propDepth := 0

	for {
		token, err := decoder.Token()
		if err != nil {
			if err == io.EOF {
				return props, nil
			}
			return nil, err
		}

		switch t := token.(type) {
		case xml.StartElement:
			if inProp {
				if propDepth == 0 {
					props = append(props, t.Name)
				}
				propDepth++
			} else if t.Name.Local == "prop" {
				inProp = true
				propDepth = 0
			}
		case xml.EndElement:
			if inProp {
				if propDepth == 0 && t.Name.Local == "prop" {
					inProp = false
				} else if propDepth > 0 {
					propDepth--
				}
			}
		}
	}
}

func propPatchResponse(href string, props []xml.Name) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>`)
	b.WriteString(`<D:multistatus xmlns:D="DAV:"><D:response><D:href>`)
	b.WriteString(xmlEscape(href))
	b.WriteString(`</D:href><D:propstat><D:prop>`)
	for i, prop := range props {
		if prop.Space == "" || prop.Space == "DAV:" {
			b.WriteString("<D:" + prop.Local + "/>")
			continue
		}
		prefix := "Z" + strconv.Itoa(i)
		b.WriteString("<" + prefix + ":" + prop.Local + " xmlns:" + prefix + `="` + xmlEscape(prop.Space) + `"/>`)
	}
	b.WriteString(`</D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response></D:multistatus>`)
	return b.String()
}

func xmlEscape(value string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(value))
	return b.String()
}

func cleanNamespacePath(escapedPath string) (string, error) {
	if escapedPath == "" {
		escapedPath = "/"
	}

	decoded, err := url.PathUnescape(escapedPath)
	if err != nil {
		return "", fmt.Errorf("invalid escaped path")
	}
	if strings.ContainsRune(decoded, '\x00') {
		return "", fmt.Errorf("invalid path: null byte")
	}
	if strings.Contains(decoded, "\\") {
		return "", fmt.Errorf("invalid path: backslash is not allowed")
	}

	for _, segment := range strings.Split(decoded, "/") {
		if segment == ".." {
			return "", fmt.Errorf("invalid path: traversal is not allowed")
		}
	}

	return path.Clean("/" + strings.TrimLeft(decoded, "/")), nil
}

func cleanDestination(r *http.Request, destination string) (string, error) {
	parsed, err := url.Parse(destination)
	if err != nil {
		return "", fmt.Errorf("invalid destination")
	}

	if parsed.IsAbs() {
		if !strings.EqualFold(parsed.Host, r.Host) {
			return "", fmt.Errorf("invalid destination: host mismatch")
		}
	} else if !strings.HasPrefix(destination, "/") {
		return "", fmt.Errorf("invalid destination: absolute path required")
	}

	escapedPath := parsed.EscapedPath()
	if escapedPath == "" {
		escapedPath = destination
	}
	cleanPath, err := cleanNamespacePath(escapedPath)
	if err != nil {
		return "", fmt.Errorf("invalid destination: %w", err)
	}

	scheme := parsed.Scheme
	if scheme == "" {
		scheme = "http"
		if proto := r.Header.Get("X-Forwarded-Proto"); proto != "" {
			scheme = strings.Split(proto, ",")[0]
		} else if r.TLS != nil {
			scheme = "https"
		}
	}
	host := parsed.Host
	if host == "" {
		host = r.Host
	}
	return scheme + "://" + host + cleanPath, nil
}
