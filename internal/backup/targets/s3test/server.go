// Package s3test is a small in-process S3 server for tests. It implements
// just the calls the backup target uses, path-style: HeadBucket, multipart
// upload (create, part, complete, abort), HeadObject, GetObject,
// DeleteObject, ListObjectsV2 and the versioning and Object Lock settings. It checks the SHA-256 checksums that
// clients send and reports the composite checksum of a multipart object, as
// S3 does.
package s3test

import (
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Server is the fake. Create it with New and close it with Close.
type Server struct {
	*httptest.Server
	Bucket string

	mu       sync.Mutex
	objects  map[string]*object
	uploads  map[string]*upload
	next     int
	partsPut int

	// FailParts makes the next n UploadPart calls fail with a 500.
	FailParts int
	// FailCreates makes the next n CreateMultipartUpload calls fail.
	FailCreates int
	// Corrupt makes every completed object lose its last byte, as a faulty
	// store would.
	Corrupt bool
	// OmitChecksums makes HeadObject leave out the checksum.
	OmitChecksums bool
	// Versioning and ObjectLock are what the bucket reports (M5-S07).
	Versioning, ObjectLock bool
	// AccessKeys records the access key id of every request.
	accessKeys map[string]int
}

type object struct {
	data     []byte
	modified time.Time
	checksum string
}

type upload struct {
	key   string
	parts map[int]part
}

type part struct {
	data []byte
	etag string
	sum  []byte
}

// New starts a server with one bucket.
func New(bucket string) *Server {
	s := &Server{Bucket: bucket, objects: map[string]*object{}, uploads: map[string]*upload{}, accessKeys: map[string]int{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// Keys returns the names of the stored objects, sorted.
func (s *Server) Keys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var keys []string
	for k := range s.objects {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Object returns the bytes of a stored object.
func (s *Server) Object(key string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.objects[key]
	if !ok {
		return nil, false
	}
	return append([]byte(nil), o.data...), true
}

// Put stores an object directly.
func (s *Server) Put(key string, data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[key] = &object{data: data, modified: time.Now()}
}

// OpenUploads is the number of multipart uploads started and not finished.
func (s *Server) OpenUploads() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.uploads)
}

// Parts is how many parts were accepted in all.
func (s *Server) Parts() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.partsPut
}

// AccessKeys returns how many requests each access key id signed.
func (s *Server) AccessKeys() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]int{}
	for k, v := range s.accessKeys {
		out[k] = v
	}
	return out
}

var credentialRe = regexp.MustCompile(`Credential=([^/]+)/`)

func fail(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>%s</Code><Message>%s</Message></Error>`, esc(code), esc(msg))
}

// esc escapes text for an XML element, as S3 does: object keys may hold
// characters such as & and <.
func esc(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	if m := credentialRe.FindStringSubmatch(r.Header.Get("Authorization")); m != nil {
		s.accessKeys[m[1]]++
	}
	s.mu.Unlock()

	path := strings.TrimPrefix(r.URL.Path, "/")
	bucket, key, _ := strings.Cut(path, "/")
	if bucket != s.Bucket {
		fail(w, http.StatusNotFound, "NoSuchBucket", "no such bucket")
		return
	}
	q := r.URL.Query()
	switch {
	case key == "" && r.Method == http.MethodHead:
		w.WriteHeader(http.StatusOK)
	case key == "" && r.Method == http.MethodGet && q.Has("versioning"):
		w.Header().Set("Content-Type", "application/xml")
		status := ""
		if s.Versioning {
			status = "<Status>Enabled</Status>"
		}
		_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><VersioningConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/">%s</VersioningConfiguration>`, status)
	case key == "" && r.Method == http.MethodGet && q.Has("object-lock"):
		if !s.ObjectLock {
			fail(w, http.StatusNotFound, "ObjectLockConfigurationNotFoundError", "Object Lock configuration does not exist for this bucket")
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		_, _ = fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><ObjectLockConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><ObjectLockEnabled>Enabled</ObjectLockEnabled></ObjectLockConfiguration>`)
	case key == "" && r.Method == http.MethodGet && q.Get("list-type") == "2":
		s.list(w, q.Get("prefix"))
	case r.Method == http.MethodPost && q.Has("uploads"):
		s.create(w, key)
	case r.Method == http.MethodPut && q.Has("uploadId"):
		s.putPart(w, r, q.Get("uploadId"), q.Get("partNumber"))
	case r.Method == http.MethodPost && q.Has("uploadId"):
		s.complete(w, r, q.Get("uploadId"))
	case r.Method == http.MethodDelete && q.Has("uploadId"):
		s.mu.Lock()
		delete(s.uploads, q.Get("uploadId"))
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodHead || r.Method == http.MethodGet:
		s.read(w, r, key)
	case r.Method == http.MethodDelete:
		s.mu.Lock()
		delete(s.objects, key)
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		fail(w, http.StatusNotImplemented, "NotImplemented", r.Method+" "+r.URL.String())
	}
}

func (s *Server) create(w http.ResponseWriter, key string) {
	s.mu.Lock()
	if s.FailCreates > 0 {
		s.FailCreates--
		s.mu.Unlock()
		fail(w, http.StatusInternalServerError, "InternalError", "injected failure")
		return
	}
	s.next++
	id := fmt.Sprintf("upload-%d", s.next)
	s.uploads[id] = &upload{key: key, parts: map[int]part{}}
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/xml")
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><InitiateMultipartUploadResult><Bucket>%s</Bucket><Key>%s</Key><UploadId>%s</UploadId></InitiateMultipartUploadResult>`, esc(s.Bucket), esc(key), esc(id))
}

func (s *Server) putPart(w http.ResponseWriter, r *http.Request, id, number string) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		fail(w, http.StatusBadRequest, "IncompleteBody", err.Error())
		return
	}
	body = decodeChunked(r, body)
	n, _ := strconv.Atoi(number)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.FailParts > 0 {
		s.FailParts--
		fail(w, http.StatusInternalServerError, "InternalError", "injected failure")
		return
	}
	u, ok := s.uploads[id]
	if !ok {
		fail(w, http.StatusNotFound, "NoSuchUpload", "no such upload")
		return
	}
	sum := sha256.Sum256(body)
	if want := r.Header.Get("x-amz-checksum-sha256"); want != "" && want != base64.StdEncoding.EncodeToString(sum[:]) {
		fail(w, http.StatusBadRequest, "BadDigest", "the SHA-256 checksum does not match")
		return
	}
	md := md5.Sum(body)
	etag := `"` + hex.EncodeToString(md[:]) + `"`
	u.parts[n] = part{data: body, etag: etag, sum: sum[:]}
	s.partsPut++
	w.Header().Set("ETag", etag)
	w.WriteHeader(http.StatusOK)
}

// decodeChunked removes aws-chunked framing, in case a client uses it.
func decodeChunked(r *http.Request, body []byte) []byte {
	if !strings.Contains(r.Header.Get("Content-Encoding"), "aws-chunked") &&
		!strings.HasPrefix(r.Header.Get("x-amz-content-sha256"), "STREAMING-") {
		return body
	}
	var out []byte
	rest := body
	for len(rest) > 0 {
		line, tail, ok := strings.Cut(string(rest), "\r\n")
		if !ok {
			break
		}
		sizeHex, _, _ := strings.Cut(line, ";")
		size, err := strconv.ParseInt(sizeHex, 16, 64)
		if err != nil || size == 0 {
			break
		}
		out = append(out, tail[:size]...)
		rest = []byte(tail[size+2:])
	}
	return out
}

type completeRequest struct {
	Parts []struct {
		PartNumber int    `xml:"PartNumber"`
		ETag       string `xml:"ETag"`
	} `xml:"Part"`
}

func (s *Server) complete(w http.ResponseWriter, r *http.Request, id string) {
	var req completeRequest
	if err := xml.NewDecoder(r.Body).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "MalformedXML", err.Error())
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.uploads[id]
	if !ok {
		fail(w, http.StatusNotFound, "NoSuchUpload", "no such upload")
		return
	}
	var data []byte
	composite := sha256.New()
	for i, p := range req.Parts {
		stored, ok := u.parts[p.PartNumber]
		if !ok || stored.etag != p.ETag || p.PartNumber != i+1 {
			fail(w, http.StatusBadRequest, "InvalidPart", "a part is missing or its ETag differs")
			return
		}
		data = append(data, stored.data...)
		composite.Write(stored.sum)
	}
	if s.Corrupt && len(data) > 0 {
		data = data[:len(data)-1]
	}
	s.objects[u.key] = &object{
		data: data, modified: time.Now(),
		checksum: fmt.Sprintf("%s-%d", base64.StdEncoding.EncodeToString(composite.Sum(nil)), len(req.Parts)),
	}
	delete(s.uploads, id)
	w.Header().Set("Content-Type", "application/xml")
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><CompleteMultipartUploadResult><Bucket>%s</Bucket><Key>%s</Key></CompleteMultipartUploadResult>`, esc(s.Bucket), esc(u.key))
}

func (s *Server) read(w http.ResponseWriter, r *http.Request, key string) {
	s.mu.Lock()
	o, ok := s.objects[key]
	s.mu.Unlock()
	if !ok {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fail(w, http.StatusNotFound, "NoSuchKey", "no such key")
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(o.data)))
	w.Header().Set("Last-Modified", o.modified.UTC().Format(http.TimeFormat))
	if o.checksum != "" && !s.OmitChecksums && r.Header.Get("x-amz-checksum-mode") == "ENABLED" {
		w.Header().Set("x-amz-checksum-sha256", o.checksum)
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(o.data)
	}
}

func (s *Server) list(w http.ResponseWriter, prefix string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var keys []string
	for k := range s.objects {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ListBucketResult><Name>` + esc(s.Bucket) + `</Name><Prefix>` + esc(prefix) + `</Prefix>`)
	fmt.Fprintf(&b, `<KeyCount>%d</KeyCount><MaxKeys>1000</MaxKeys><IsTruncated>false</IsTruncated>`, len(keys))
	for _, k := range keys {
		o := s.objects[k]
		fmt.Fprintf(&b, `<Contents><Key>%s</Key><LastModified>%s</LastModified><Size>%d</Size></Contents>`,
			esc(k), o.modified.UTC().Format("2006-01-02T15:04:05.000Z"), len(o.data))
	}
	b.WriteString(`</ListBucketResult>`)
	w.Header().Set("Content-Type", "application/xml")
	_, _ = io.WriteString(w, b.String())
}
